// Package metalogin is HACHI's own shell around mautrix-meta's Instagram and Messenger sign-in with a name and a password
// (task #570). The connector drives Meta's screens and asks its questions; what is missing there is here:
//   - a refused answer keeps its step and has a closed code of its own, in place of English words before the next step;
//   - what ends a sign-in ends it, with a code that says what it was: an error after a code is not a wrong code;
//   - a code or an approval can be asked for again, or left for another way (login.Actor);
//   - an inbox that did not load is loaded again without a new sign-in.
//
// Nothing typed is kept but the name, and no words of Meta's go into a code, an error or a log line.
package metalogin

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/loginerrors"
	"maunium.net/go/mautrix/bridgev2"
)

// Our own codes, beside Meta's and the connector's (each network's login_states.json lists them all). The page words each
// one; the English is for a page older than its words.
const (
	codeWrongPassword = "HACHI.META.WRONG_PASSWORD"
	codeUnknownName   = "HACHI.META.UNKNOWN_NAME"
	codeRefused       = "HACHI.META.DETAILS_REFUSED"
	codeCaptchaWrong  = "HACHI.META.CAPTCHA_WRONG"
	codeWrongCode     = "HACHI.META.WRONG_CODE"
	codeNotChecked    = "HACHI.META.CODE_NOT_CHECKED"
	codeNotSent       = "HACHI.META.CODE_NOT_SENT"
	codeNoOtherWay    = "HACHI.META.NO_OTHER_WAY"
	codeUnreachable   = "HACHI.META.UNREACHABLE"
	codeStoppedAtCode = "HACHI.META.STOPPED_AT_CODE"
	codeUnknownScreen = "HACHI.META.UNKNOWN_SCREEN"
	codeHalfSignedIn  = "HACHI.META.HALF_SIGNED_IN"
	codeStopped       = "HACHI.META.STOPPED"
)

const (
	actionResend     = "resend"
	actionAnotherWay = "another-way"

	againField   = "again"
	againResend  = "Send it again"
	againAnother = "Use another way"

	inboxField = "retry"
	inboxAgain = "Retry loading inbox"
)

// Statuses: a 4xx keeps the step for another try (internal/login's retryable), anything else ends the sign-in.
func stays(code, words string) error {
	return bridgev2.RespError{ErrCode: code, Err: words, StatusCode: http.StatusBadRequest}
}

func ends(code, words string) error {
	return bridgev2.RespError{ErrCode: code, Err: words, StatusCode: http.StatusBadGateway}
}

// Browser is what the shell needs of the connector's browser (bloks.Browser).
type Browser interface {
	AskedAgain() string
	CanTryAnotherWay() bool
	CanResend() bool
	TryAnotherWay(ctx context.Context) error
	ResendCode(ctx context.Context) (pressed bool, err error)
}

// Native is the connector's sign-in.
type Native interface {
	bridgev2.LoginProcessWithParams
	bridgev2.LoginProcessUserInput
	bridgev2.LoginProcessCookies
	bridgev2.LoginProcessDisplayAndWait
	// Page is its browser, or nil when none is open.
	Page() Browser
	// SignedIn: Meta said yes, the account is not here yet; an empty submit loads it.
	SignedIn() bool
	// Continue shows where the browser is now.
	Continue(ctx context.Context) (*bridgev2.LoginStep, error)
	// StartOver forgets the last try: the next name and password start a new one.
	StartOver(ctx context.Context) error
	// Cause is what a failed step really was, err when nothing more is known. It can hold Meta's words: for the rules here, never for a log or a page.
	Cause(err error) error
}

// Options are what differs between the two networks.
type Options struct {
	Network string // "instagram", "messenger": in our step ids
	App     string // "Instagram", "Facebook": who answers, in the words
	Form    string // the id of the name and password step
	// Resubmit: these errors at the first form are Meta's odd answer to a new device, and the same name and password are
	// sent once more by themselves.
	Resubmit func(innerStepID string, err error) bool
	// SavedName fills in the name on a reconnect ("" leaves what the connector gave).
	SavedName func(login *bridgev2.UserLogin) string
	// PIN reads the connector's history PIN step (Messenger).
	PIN func(step *bridgev2.LoginStep) (*bridgev2.LoginStep, error)
}

// What is on show. Codes and approvals are ways to confirm; the names are the ends of their step ids.
const (
	atForm        = "form"
	atPassword    = "password"
	atTOTP        = "code.totp"
	atSMS         = "code.sms"
	atWhatsApp    = "code.whatsapp"
	atEmail       = "code.email"
	atBackup      = "code.backup"
	atApprove     = "approve"
	atNumber      = "approve.number"
	atNotApproved = "approve_refused"
	atNoSMS       = "sms_unavailable"
	atCaptcha     = "captcha"
	atProfile     = "account_manager"
	atInbox       = "inbox_retry"
	atPIN         = "history_pin"
	atOther       = "other"
)

func isCode(at string) bool    { return strings.HasPrefix(at, "code.") }
func isApprove(at string) bool { return at == atApprove || at == atNumber }

type Login struct {
	o  Options
	in Native

	// One step is answered at a time (login.Session); only an action on an approval comes while Wait runs (mu).
	at      string
	inner   string              // the connector's id of the step on show
	shown   *bridgev2.LoginStep // as the page has it
	way     string              // the way picked from Meta's list, as Meta names it
	point   string              // the number or address picked
	profile string              // the Instagram profile picked

	mu      sync.Mutex
	actions []string                // what the step on show takes
	waits   bool                    // it is an approval
	asked   string                  // an action for the Wait that is running, or about to
	cancel  context.CancelCauseFunc // ends that Wait's look at Meta
}

func New(in Native, o Options) *Login { return &Login{o: o, in: in} }

func (l *Login) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	return l.StartWithParams(ctx, bridgev2.LoginStartParams{})
}

func (l *Login) StartWithParams(ctx context.Context, params bridgev2.LoginStartParams) (*bridgev2.LoginStep, error) {
	step, err := l.next(ctx)(l.in.StartWithParams(ctx, params))
	if err == nil && l.at == atForm && params.Override != nil && l.o.SavedName != nil {
		if name := l.o.SavedName(params.Override); name != "" {
			fillIn(step, "username", name)
		}
	}
	return step, err
}

func (l *Login) Cancel() { l.in.Cancel() }

func (l *Login) SubmitUserInput(ctx context.Context, input map[string]string) (*bridgev2.LoginStep, error) {
	switch l.at {
	case atNotApproved, atNoSMS:
		if input[againField] == againResend {
			return l.act(ctx, actionResend)
		}
		return l.act(ctx, actionAnotherWay)
	case atInbox:
		return l.next(ctx)(l.in.SubmitUserInput(ctx, map[string]string{}))
	}
	if v := input["mfatype"]; v != "" {
		l.way, l.point = v, ""
	} else if v = input["contact_point"]; v != "" {
		l.point = v
	} else if v = input["account"]; v != "" && l.at == atProfile {
		l.profile = v
	}
	again := maps.Clone(input) // the connector takes fields out of what it is given
	step, err := l.in.SubmitUserInput(ctx, input)
	if err != nil && l.at == atForm && l.o.Resubmit != nil && l.o.Resubmit(l.inner, err) {
		// Not after a real answer: another wrong try can lock the account.
		if said := sentence(l.in.Cause(err)); blame(said) == "" && !suspendedText.MatchString(said) && !bloks.SaysTooMany(dialogText(l.in.Cause(err))) {
			step, err = l.in.SubmitUserInput(ctx, again)
		}
	}
	return l.next(ctx)(step, err)
}

func (l *Login) SubmitCookies(ctx context.Context, fields map[string]string) (*bridgev2.LoginStep, error) {
	return l.next(ctx)(l.in.SubmitCookies(ctx, fields))
}

// Actions, Act: login.Actor.
func (l *Login) Actions() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.actions
}

func (l *Login) Act(ctx context.Context, action string) (*bridgev2.LoginStep, error) {
	l.mu.Lock()
	if !l.waits {
		l.mu.Unlock()
		return l.act(ctx, action)
	}
	// Wait is asking Meta about the approval: it lets go, does the action and gives what comes next.
	defer l.mu.Unlock()
	l.asked = action
	if l.cancel != nil {
		l.cancel(bridgev2.ErrLoginStepCancelled)
	}
	return nil, nil
}

func (l *Login) Wait(ctx context.Context) (*bridgev2.LoginStep, error) {
	wctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	l.mu.Lock()
	l.cancel = cancel
	if l.asked != "" {
		cancel(bridgev2.ErrLoginStepCancelled)
	}
	l.mu.Unlock()
	step, err := l.in.Wait(wctx)
	l.mu.Lock()
	action := l.asked
	l.asked, l.cancel = "", nil
	l.mu.Unlock()
	if action == "" || err == nil || ctx.Err() != nil || !errors.Is(err, bridgev2.ErrLoginStepCancelled) {
		return l.next(ctx)(step, err) // an answer from Meta wins over the action
	}
	shown, at := l.shown, l.at
	step, err = l.act(ctx, action)
	if status(err) == http.StatusBadRequest {
		// Meta gave no other way: the approval goes on as it was.
		l.at, l.shown = at, shown
		return shown, nil
	}
	return step, err
}

// act does an action on the step on show.
func (l *Login) act(ctx context.Context, action string) (*bridgev2.LoginStep, error) {
	b := l.in.Page()
	if b == nil {
		return nil, ends(codeStopped, l.o.App+" stopped this sign-in. Try again.")
	}
	from := l.at
	if action == actionResend && isCode(from) {
		pressed, err := b.ResendCode(ctx)
		if err != nil {
			return nil, l.notSent()
		} else if pressed {
			l.at = ""
			return l.next(ctx)(l.in.Continue(ctx))
		}
	}
	if err := b.TryAnotherWay(ctx); err != nil {
		if action == actionResend {
			return nil, l.notSent()
		}
		return nil, stays(codeNoOtherWay, l.o.App+" has no other way to check that it is you.")
	}
	l.at = ""
	step, err := l.in.Continue(ctx)
	if action == actionResend {
		// The same way, and the same number or address, once more.
		if way := sameWay(step, l.way, from); err == nil && way != "" {
			step, err = l.in.SubmitUserInput(ctx, map[string]string{"mfatype": way})
		}
		if point := option(step, "contact_point", func(o string) bool { return o == l.point }); err == nil && point != "" {
			step, err = l.in.SubmitUserInput(ctx, map[string]string{"contact_point": point})
		}
	}
	return l.next(ctx)(step, err)
}

func (l *Login) notSent() error {
	return stays(codeNotSent, l.o.App+" did not send a new code. The last one still works.")
}

// option is the first choice of a select field that fits, or "".
func option(step *bridgev2.LoginStep, field string, fits func(string) bool) string {
	if step == nil || step.UserInputParams == nil {
		return ""
	}
	for _, f := range step.UserInputParams.Fields {
		if f.ID == field {
			if i := slices.IndexFunc(f.Options, fits); i >= 0 {
				return f.Options[i]
			}
		}
	}
	return ""
}

// sameWay finds in Meta's list the way that was used: by its name when it was picked there, else by its kind.
func sameWay(step *bridgev2.LoginStep, way, at string) string {
	if at == atNotApproved {
		at = atApprove
	}
	if found := option(step, "mfatype", func(o string) bool { return way != "" && o == way && kindOfWay(o) == at }); found != "" {
		return found
	}
	if at == atNumber {
		at = atApprove
	}
	return option(step, "mfatype", func(o string) bool { return kindOfWay(o) == at })
}

func kindOfWay(label string) string {
	label = strings.ToLower(label)
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(label, w) })
	}
	switch {
	case has("whatsapp"):
		return atWhatsApp
	case has("authentication app", "authenticator app"):
		return atTOTP
	case has("backup code"):
		return atBackup
	case has("text message", "sms"):
		return atSMS
	case has("another device", "notification"):
		return atApprove
	case has("email"):
		return atEmail
	case has("password"):
		return atPassword
	}
	return ""
}

// next turns the connector's answer into what the page gets.
func (l *Login) next(ctx context.Context) func(*bridgev2.LoginStep, error) (*bridgev2.LoginStep, error) {
	return func(step *bridgev2.LoginStep, err error) (*bridgev2.LoginStep, error) {
		for range 3 {
			if err != nil {
				return l.failed(ctx, err)
			} else if step == nil {
				return nil, ends(codeStopped, l.o.App+" stopped this sign-in. Try again.")
			} else if o := option(step, "code_action", func(o string) bool { return o == "Enter code" }); o != "" {
				// Instagram's list before the code page: its other choices are the code step's actions.
				step, err = l.in.SubmitUserInput(ctx, map[string]string{"code_action": o})
				continue
			} else if ok := l.okOfCodeBox(step); ok != "" {
				// Instagram's box over the code page about the code just typed. The page under it asks again.
				tooMany := bloks.SaysTooMany(step.Instructions)
				if step, err = l.in.SubmitUserInput(ctx, map[string]string{"dialog_action": ok}); err == nil && step != nil && l.kind(step) == l.at {
					return nil, l.codeRefused(tooMany)
				}
				continue
			}
			return l.show(ctx, step)
		}
		return nil, ends(codeStopped, l.o.App+" stopped this sign-in. Try again.")
	}
}

func isDialog(step *bridgev2.LoginStep) bool { return strings.HasSuffix(step.StepID, ".dialog") }

func (l *Login) okOfCodeBox(step *bridgev2.LoginStep) string {
	if !isCode(l.at) || !isDialog(step) || step.UserInputParams == nil || len(step.UserInputParams.Fields) != 1 ||
		len(step.UserInputParams.Fields[0].Options) != 1 || (!bloks.SaysWrongCode(step.Instructions) && !bloks.SaysTooMany(step.Instructions)) {
		return ""
	}
	return step.UserInputParams.Fields[0].Options[0]
}

func (l *Login) codeRefused(tooMany bool) error {
	if tooMany {
		return stays(loginerrors.RateLimited.ErrCode, l.o.App+" saw too many tries. Wait a few minutes.")
	}
	return stays(codeWrongCode, "That code is not right. Use the newest one.")
}

var (
	tapNumber = regexp.MustCompile(`(?i)\btap (\d{1,3})\b`)
	digitsIn  = regexp.MustCompile(`(?i)\b(\d{1,2})[- ]digit`)
)

// kind is what a step of the connector's asks.
func (l *Login) kind(step *bridgev2.LoginStep) string {
	switch id := step.StepID; {
	case id == "fi.mau.meta.instagram.credentials", strings.HasSuffix(id, ".email_password"):
		return atForm
	case strings.HasSuffix(id, ".password"):
		return atPassword
	case strings.HasSuffix(id, ".totp"):
		return atTOTP
	case strings.HasSuffix(id, ".sms"):
		return atSMS
	case strings.HasSuffix(id, ".whatsapp"):
		return atWhatsApp
	case strings.HasSuffix(id, ".backup_code"):
		return atBackup
	case strings.HasSuffix(id, ".otp_code"):
		// Meta's one page for a code sent somewhere: its sentence may say where.
		if k := kindOfWay(step.Instructions); k == atSMS || k == atWhatsApp || k == atTOTP {
			return k
		}
		return atEmail
	case strings.HasSuffix(id, ".afad_wait"):
		if tapNumber.MatchString(step.Instructions) {
			return atNumber
		}
		return atApprove
	case strings.HasSuffix(id, ".captcha"):
		return atCaptcha
	case strings.HasSuffix(id, ".account_manager"):
		return atProfile
	case strings.HasSuffix(id, ".inbox_retry"):
		return atInbox
	case strings.HasSuffix(id, ".history_pin"):
		return atPIN
	}
	return atOther
}

func (l *Login) show(ctx context.Context, step *bridgev2.LoginStep) (*bridgev2.LoginStep, error) {
	if step.Type == bridgev2.LoginStepTypeComplete {
		return step, nil
	} else if strings.HasSuffix(step.StepID, ".google_oauth") {
		// Meta's own Google page: the connector can open it and cannot use what comes back.
		return nil, ends(loginerrors.MandatoryOAuth.ErrCode, l.o.App+" asks for Google sign-in, which Hachi can't use yet.")
	}
	at, why := l.kind(step), ""
	if b := l.in.Page(); b != nil {
		why = b.AskedAgain()
	}
	again := at == l.at
	switch {
	case isDialog(step):
		if suspendedText.MatchString(step.Instructions) {
			return nil, l.suspended()
		} else if l.at != atForm {
			break
		}
		// Instagram's own box about the name or the password: the form asks again, on a fresh page.
		if code := blame(step.Instructions); code != "" {
			if err := l.in.StartOver(ctx); err != nil {
				return nil, ends(codeStopped, l.o.App+" stopped this sign-in. Try again.")
			}
			return nil, l.formRefused(code)
		} else if bloks.SaysTooMany(step.Instructions) {
			return nil, l.tooMany()
		}
	case again && (at == atForm || at == atPassword):
		l.inner = step.StepID
		if suspendedText.MatchString(why) {
			return nil, l.suspended()
		} else if bloks.SaysTooMany(why) {
			return nil, l.tooMany()
		} else if code := blame(why); code != "" {
			return nil, l.formRefused(code)
		} else if why == "" && unreachable(l.in.Cause(nil)) {
			return nil, stays(codeUnreachable, l.o.App+" could not be reached. Try again.")
		}
		return nil, l.formRefused(codeRefused)
	case again && isCode(at):
		if strings.Contains(why, "was not sent to") {
			return nil, stays(codeNotChecked, "The code did not get to "+l.o.App+". Send it again.")
		}
		return nil, l.codeRefused(bloks.SaysTooMany(why))
	case again && at == atCaptcha:
		// Meta has a new picture each time, so the new step goes with the reason.
		l.shown = step
		return step, stays(codeCaptchaWrong, "Not quite. Try this one.")
	case at == atPIN && l.o.PIN != nil:
		out, err := l.o.PIN(step)
		if out != nil {
			l.on(atPIN, step.StepID, out)
		}
		return out, err
	}

	out := *step
	if p := step.UserInputParams; p != nil {
		params := *p
		params.Fields = slices.Clone(p.Fields)
		out.UserInputParams = &params
	}
	switch {
	case at == atForm:
		out.StepID = l.o.Form
		if l.at == atProfile {
			// The profile picked has a name and a password of its own.
			out.StepID = l.id("profile_password")
			fillIn(&out, "username", l.profile)
		}
	case isCode(at):
		out.StepID = l.id(at)
		n := 0
		if m := digitsIn.FindStringSubmatch(step.Instructions); m != nil {
			n, _ = strconv.Atoi(m[1])
		} else if strings.HasSuffix(step.StepID, ".totp") || strings.HasSuffix(step.StepID, ".sms") || strings.HasSuffix(step.StepID, ".whatsapp") {
			n = 6
		}
		if at != atBackup && n >= 4 && n <= 10 && len(out.UserInputParams.Fields) == 1 {
			out.UserInputParams.Fields[0].MinLength, out.UserInputParams.Fields[0].MaxLength = n, n
		}
	case isApprove(at):
		out.StepID = l.id(at)
	case at == atProfile:
		l.profile = ""
	}
	l.on(at, step.StepID, &out)
	return &out, nil
}

// on puts a step on show, with its actions in its id.
func (l *Login) on(at, inner string, step *bridgev2.LoginStep) {
	var actions []string
	if b := l.in.Page(); b != nil && (isCode(at) || isApprove(at)) {
		if at != atTOTP && at != atBackup && b.CanResend() {
			actions = append(actions, actionResend)
		}
		if b.CanTryAnotherWay() {
			actions = append(actions, actionAnotherWay)
		}
	}
	for _, a := range actions {
		step.StepID += "+" + a
	}
	l.at, l.inner, l.shown = at, inner, step
	l.mu.Lock()
	defer l.mu.Unlock()
	l.actions, l.waits, l.asked = actions, isApprove(at), ""
}

func (l *Login) id(name string) string { return "hachi." + l.o.Network + ".login." + name }

func fillIn(step *bridgev2.LoginStep, field, value string) {
	if step == nil || step.UserInputParams == nil {
		return
	}
	for i := range step.UserInputParams.Fields {
		if step.UserInputParams.Fields[i].ID == field {
			step.UserInputParams.Fields[i].DefaultValue = value
		}
	}
}

// choose is a step of our own: a few buttons.
func (l *Login) choose(at, name, words, field string, options ...string) (*bridgev2.LoginStep, error) {
	step := &bridgev2.LoginStep{
		Type: bridgev2.LoginStepTypeUserInput, StepID: l.id(name), Instructions: words,
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{{
			Type: bridgev2.LoginInputFieldTypeSelect, ID: field, Name: words, Options: options, DefaultValue: options[0],
		}}},
	}
	l.on(at, step.StepID, step)
	return step, nil
}

func (l *Login) formRefused(code string) error {
	switch code {
	case codeWrongPassword:
		return stays(code, "That password is not right.")
	case codeUnknownName:
		return stays(code, l.o.App+" has no account with this name.")
	}
	return stays(codeRefused, l.o.App+" said no to this sign-in and did not say why. Check the password first.")
}

func (l *Login) tooMany() error {
	return ends(loginerrors.RateLimited.ErrCode, l.o.App+" saw too many tries. Wait a few minutes, then try again.")
}

func (l *Login) suspended() error {
	return ends(loginerrors.AccountSuspended.ErrCode, l.o.App+" has suspended this account.")
}

// Meta's sentences about a name, a password and an account, in English as the sign-in asks for them.
var (
	unknownNameText   = regexp.MustCompile(`(?i)(isn['’]t|is not|not) connected to an? ([\w]+ )?account|(can['’]t|cannot|couldn['’]t|could not) find (an |your |that |the )?account|(doesn['’]t|does not) belong to an account|no account found|invalid email address`)
	wrongPasswordText = regexp.MustCompile(`(?i)(incorrect|wrong|invalid) (username or |email or )?password|password( [\w'’]+){0,4} (is|was) (incorrect|wrong|not correct)|(login|log in) (info|information|details)( [\w'’]+){0,3} (is|was|are) (incorrect|wrong)|wrong credentials`)
	suspendedText     = regexp.MustCompile(`(?i)account( [\w'’]+){0,2} (suspended|disabled)|(suspended|disabled) your account`)
	unknownScreenText = regexp.MustCompile(`(?i)unexpected new screen|can't handle new screen|unimplemented function|unexpected state `)
)

// blame says which box a sentence of Meta's is about, or "".
func blame(text string) string {
	if unknownNameText.MatchString(text) {
		return codeUnknownName
	} else if wrongPasswordText.MatchString(text) {
		return codeWrongPassword
	}
	return ""
}

// sentence is what an error says: Meta's own words when a box or a refusal of its is under it (the error itself has none).
func sentence(err error) string {
	var dialog *bloks.DialogError
	var refused bloks.CheckpointError
	if errors.As(err, &dialog) {
		return dialog.Message
	} else if errors.As(err, &refused) {
		return refused.Error()
	} else if err == nil {
		return ""
	}
	return err.Error()
}

func status(err error) int {
	var re bridgev2.RespError
	if errors.As(err, &re) {
		return re.StatusCode
	}
	return 0
}

func codeOf(err error) string {
	var re bridgev2.RespError
	if errors.As(err, &re) {
		return re.ErrCode
	}
	return ""
}

func unreachable(err error) bool {
	return errors.Is(err, httpclient.ErrRequestFailed) || errors.Is(err, httpclient.ErrResponseReadFailed) ||
		errors.Is(err, httpclient.ErrMaxRetriesReached) || errors.Is(err, context.DeadlineExceeded) || httpclient.IsClientHTTPError(err)
}

// failed says what an error of the connector's is: a reason on the step on show, a step that helps, or the end.
func (l *Login) failed(ctx context.Context, err error) (*bridgev2.LoginStep, error) {
	if ctx.Err() != nil {
		return nil, err // the sign-in was cancelled or ran out of time: the session says so
	}
	cause, code := l.in.Cause(err), codeOf(err)
	said := sentence(cause)
	b := l.in.Page()
	switch code {
	case loginerrors.Checkpoint.ErrCode, loginerrors.Challenge.ErrCode, loginerrors.Consent.ErrCode,
		"FI.MAU.META_UNSUPPORTED_WEB_CHECKPOINT", "FI.MAU.META_WEB_CHECKPOINT_CAPTCHA", "FI.MAU.META_UNSUPPORTED_CAA_STEP", "FI.MAU.IG_CAA_FALLBACK_DISABLED":
		// To be confirmed in the app or on the website: the connector package knows these by their codes, and where a
		// window can open the sign-in stays. As it was.
		return nil, err
	case loginerrors.HistoryPINLimit.ErrCode:
		return nil, err
	case loginerrors.AFADStopped.ErrCode:
		var options []string
		if b != nil && b.CanResend() {
			options = append(options, againResend)
		}
		if b != nil && b.CanTryAnotherWay() {
			options = append(options, againAnother)
		}
		if len(options) > 0 {
			return l.choose(atNotApproved, atNotApproved, "The request was not approved in time.", againField, options...)
		}
		return nil, ends(code, "The request was not approved in time. Try again.")
	case loginerrors.NoSMSAvailable.ErrCode:
		if b != nil && b.CanTryAnotherWay() {
			return l.choose(atNoSMS, atNoSMS, l.o.App+" can't send a text right now.", againField, againAnother)
		}
		return nil, ends(code, l.o.App+" can't send a text right now.")
	case loginerrors.PhoneNumber.ErrCode, loginerrors.InvalidUsername.ErrCode:
		if l.at == atForm { // said before anything went to Meta
			return nil, err
		}
	case loginerrors.RateLimited.ErrCode, "M_LIMIT_EXCEEDED":
		return nil, l.tooMany()
	case loginerrors.AccountSuspended.ErrCode:
		return nil, l.suspended()
	case loginerrors.MissingCookies.ErrCode, loginerrors.TokenExchange.ErrCode, "FI.MAU.IG_MISSING_AUTH":
		return nil, ends(codeHalfSignedIn, l.o.App+" did not finish the sign-in. If two-factor is off, turn it on, then try again.")
	case loginerrors.TokenInvalidated.ErrCode, loginerrors.NoSupportedMFA.ErrCode, loginerrors.MandatoryPasskey.ErrCode, loginerrors.MandatoryOAuth.ErrCode,
		"FI.MAU.META_ACCOUNT_RECOVERY_REQUIRED", "FI.MAU.META_PASSWORD_RESET_REQUIRED", "FI.MAU.META_RISKY_CONTACT_POINT",
		"FI.MAU.META_ACCOUNT_PENDING_DELETION", "FI.MAU.META_UNINFORMATIVE_ERROR":
		var re bridgev2.RespError
		errors.As(err, &re)
		return nil, ends(code, re.Err) // the connector's own words
	}
	switch {
	case errors.Is(cause, httpclient.ErrRateLimited), bloks.SaysTooMany(dialogText(cause)):
		return nil, l.tooMany()
	case suspendedText.MatchString(said):
		return nil, l.suspended()
	}
	if l.in.SignedIn() {
		if code == loginerrors.InboxLoadFailed.ErrCode || code == loginerrors.Unknown.ErrCode || unreachable(cause) {
			name := l.id(atInbox)
			step, err := l.choose(atInbox, atInbox, "You're signed in. Your messages are not here yet.", inboxField, inboxAgain)
			if l.o.Network == "instagram" { // the connector has such a step of its own
				name = "fi.mau.meta.instagram.inbox_retry"
			}
			step.StepID, l.inner = name, name
			return step, err
		}
		return nil, ends(codeStopped, l.o.App+" stopped this sign-in. Try again.")
	}
	if l.at == atForm {
		var refused bloks.CheckpointError
		stay := error(nil)
		if code := blame(said); code != "" {
			stay = l.formRefused(code)
		} else if strings.Contains(said, "assistive_login_confirmation") {
			// Instagram's page for a name it can't place. It also comes for a right one on a new device, but not twice (Resubmit).
			stay = l.formRefused(codeUnknownName)
		} else if unreachable(cause) || code == "FI.MAU.META_CAA_REQUEST_FAILED" {
			stay = stays(codeUnreachable, l.o.App+" could not be reached. Try again.")
		} else if errors.As(cause, &refused) {
			stay = l.formRefused(codeRefused)
		}
		if stay != nil {
			if err = l.in.StartOver(ctx); err == nil {
				return nil, stay
			}
		}
	}
	switch {
	case unreachable(cause), code == "FI.MAU.META_CAA_REQUEST_FAILED", code == loginerrors.ClientHTTPFailed.ErrCode:
		return nil, ends(codeUnreachable, l.o.App+" could not be reached. Try again.")
	case unknownScreenText.MatchString(said):
		return nil, ends(codeUnknownScreen, l.o.App+" asked for something Hachi doesn't know yet.")
	case isCode(l.at):
		return nil, ends(codeStoppedAtCode, "The sign-in stopped. It wasn't the code. Start again.")
	}
	return nil, ends(codeStopped, l.o.App+" stopped this sign-in. Try again.")
}

// dialogText is a box of Meta's under an error, or "": only its words can ask to wait, a program's can say "too many".
func dialogText(err error) string {
	var dialog *bloks.DialogError
	if errors.As(err, &dialog) {
		return dialog.Message
	}
	return ""
}
