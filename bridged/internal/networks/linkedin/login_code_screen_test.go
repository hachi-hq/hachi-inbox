package linkedin_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
)

const (
	challengeID = "challenge-1"
	screens     = "com.linkedin.sdui.flagshipnav.trustinterventions."
)

func action(kind, value string) string {
	return `{"$type":"proto.sdui.actions.core.` + kind + `","value":` + value + `}`
}

func request(id, keys, payload string) string {
	return action("ServerRequest", `{"requestId":"`+id+`","requestedArguments":{"$type":"proto.sdui.actions.requests.RequestedArguments","requestedStateKeys":[`+keys+`],"payload":`+payload+`}}`)
}

func answer(actions ...string) string {
	return `0:{"response":{"$type":"proto.sdui.responses.ServerRequestResponse","errors":[],"completionAction":{"actions":[` + strings.Join(actions, ",") + `]}}}` + "\n"
}

func key(id string) string { return `{"key":{"value":{"$case":"id","id":"` + id + `"}}}` }

// codeScreen is LinkedIn asking for a check with a screen, in the shape its answers had on 2026-12-22 (values made up).
type codeScreen struct {
	screen string
	posts  []string
	sent   []map[string]any
}

func (l *codeScreen) RoundTrip(req *http.Request) (*http.Response, error) {
	reply := func(body string, cookies ...string) (*http.Response, error) {
		h := http.Header{"X-Li-Application-Version": {"0.2.1"}, "Set-Cookie": {`JSESSIONID="ajax:1"; Path=/`}}
		for _, c := range cookies {
			h.Add("Set-Cookie", c)
		}
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	}
	if req.Method == http.MethodGet {
		row, _ := json.Marshal(loginRow)
		return reply(`<script id="rehydrate-data">window.__como_rehydration__ = [` + string(row) + `]</script>`)
	}
	id := req.URL.Query().Get("sduiid")
	short := id[strings.LastIndex(id, ".")+1:]
	raw, _ := io.ReadAll(req.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	l.posts, l.sent = append(l.posts, short), append(l.sent, body)
	flow := `{"flowData":{"challengeId":"` + challengeID + `","challengeType":1}}`
	switch short {
	case "authenticate":
		if strings.Contains(string(raw), `"chpToken"`) {
			return reply(answer(action("Navigate", `{"content":{"$case":"url","url":{"urlValue":{"url":"/feed/"}}}}`)), "li_at=session; Path=/")
		}
		done := request("com.linkedin.sdui.requests.login.authenticate", "", `{"authenticationType":"AuthenticationType_UNKNOWN","chpToken":"proof","challengeId":"`+challengeID+`"}`)
		return reply(answer(action("ObserveWorkflowAction", `{"onUpdate":{"actions":[`+done+`]}}`),
			request("com.linkedin.sdui.requests.challenges.routeToChallengeRequest", "", flow)))
	case "routeToChallengeRequest":
		return reply(answer(action("Navigate", `{"content":{"$case":"screen","screen":{"screenId":"`+screens+l.screen+`","pageKey":"email_pin","requestedArguments":{"requestedStateKeys":[],"payload":`+flow+`}}}}`)))
	case l.screen:
		return reply(`a:["$","$L3",null,{"modelStates":[` +
			`{"key":` + key("emailPinInput") + `,"value":{"$case":"stringValue","stringValue":""}},` +
			`{"key":` + key("rememberDevice") + `,"value":{"$case":"booleanValue","booleanValue":true}}],"children":[` +
			request("com.linkedin.sdui.requests.trustintervention.recordChallengeShownAuditLog", "", `{"challengeId":"`+challengeID+`"}`) + `,` +
			request("com.linkedin.sdui.requests.challenges.verifyChallengeRequest", key("emailPinInput")+`,`+key("rememberDevice"), flow) + `]}]` + "\n")
	case "verifyChallengeRequest":
		if strings.Contains(string(raw), `"value":"222222"`) {
			return reply(answer(action("SetState", `{"state":{"key":`+key("flow")+`,"value":{"$case":"stringValue","stringValue":"Resolved"}}}`)))
		}
		return reply(answer(action("ReplaceComponent", `{"content":{"newComponent":["$","p",null,{"children":["That code is wrong"]}]}}`)))
	}
	return reply(answer())
}

func checkOf(t *testing.T, err error) *linkedingo.PasswordCheckpoint {
	t.Helper()
	var loginErr *linkedingo.PasswordLoginError
	if !errors.As(err, &loginErr) || loginErr.Checkpoint() == nil {
		t.Fatalf("no check came back: %v", err)
	}
	return loginErr.Checkpoint()
}

// From a place LinkedIn does not know, it takes the password and then asks for the code it mailed, with a screen (task #570).
// Until 2026-12-22 every such sign-in ended as "bad_response".
func TestEmailCodeAskedWithAScreen(t *testing.T) {
	li := &codeScreen{screen: "EmailPinChallengeScreenData"}
	ctx := context.Background()
	_, err := linkedingo.NewPasswordLoginClient(&http.Client{Transport: li}).Login(ctx, "probe@example.invalid", "made-up")
	check := checkOf(t, err)
	if check.Kind() != linkedingo.PasswordCheckpointEmail {
		t.Fatalf("kind = %q, want email", check.Kind())
	}

	_, err = check.SubmitCode(ctx, "111111")
	if !linkedingo.IsPasswordLoginError(err, linkedingo.PasswordLoginRejected) || checkOf(t, err).Kind() != linkedingo.PasswordCheckpointEmail {
		t.Fatalf("a wrong code must be refused and leave the check open: %v", err)
	}
	session, err := check.SubmitCode(ctx, "222222")
	if err != nil || session == nil || session.Cookies.GetCookie("li_at") != "session" {
		t.Fatalf("the right code did not sign in: %v", err)
	}

	want := "authenticate routeToChallengeRequest EmailPinChallengeScreenData recordChallengeShownAuditLog verifyChallengeRequest verifyChallengeRequest authenticate"
	if got := strings.Join(li.posts, " "); got != want {
		t.Errorf("requests:\n got %s\nwant %s", got, want)
	}
	states, _ := json.Marshal(li.sent[5]["states"])
	if s := string(states); !strings.Contains(s, `"key":"emailPinInput"`) || !strings.Contains(s, `"value":true`) {
		t.Errorf("the check's fields were not all sent: %s", s)
	}
}

// A picture check cannot be done here: the sign-in must say so, and send nothing more.
func TestCaptchaScreenIsNotAnswered(t *testing.T) {
	li := &codeScreen{screen: "ReCaptchaChallengeScreenData"}
	_, err := linkedingo.NewPasswordLoginClient(&http.Client{Transport: li}).Login(context.Background(), "probe@example.invalid", "made-up")
	if !linkedingo.IsPasswordLoginError(err, linkedingo.PasswordLoginChallenge) || checkOf(t, err).Kind() != "" || checkOf(t, err).Page() != linkedingo.PasswordCheckpointPageCaptcha {
		t.Fatalf("err = %v, want a check of no kind", err)
	}
	if got := strings.Join(li.posts, " "); got != "authenticate routeToChallengeRequest" {
		t.Errorf("requests: %s", got)
	}
}
