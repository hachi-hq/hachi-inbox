package bloks

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

// Synthetic pages of Meta's (task #570): a text, a box to type in, buttons. A button opens a box of Meta's ("box:<text>"),
// goes to a page ("to:<name>") or asks the server without an answer to see ("ask").

func text(s string) *BloksTreeNode { return &BloksTreeNode{&BloksTreeLiteral{s}} }

func comp(id BloksComponentID, attrs map[BloksAttributeID]*BloksTreeNode, children ...*BloksTreeComponent) *BloksTreeComponent {
	c := &BloksTreeComponent{ComponentID: id, Attributes: map[BloksAttributeID]*BloksTreeNode{}}
	for k, v := range attrs {
		c.Attributes[k] = v
	}
	if len(children) > 0 {
		list := BloksTreeComponentList(children)
		c.Attributes["children"] = &BloksTreeNode{&list}
		for _, child := range children {
			child.parent = c
		}
	}
	return c
}

func lit(v any) BloksScriptNode { return BloksScriptNode{BloksLiteralOf(v)} }

func call(name BloksFunctionID, args ...BloksScriptNode) BloksScriptNode {
	return BloksScriptNode{&BloksScriptFuncall{Function: name, Args: args}}
}

func button(label, does string) *BloksTreeComponent {
	script := call("bk.action.navigation.OpenUrl", lit(does))
	if words, ok := strings.CutPrefix(does, "box:"); ok {
		script = call("bk.action.dialog.OpenDialog", call("bk.action.tree.Make", lit(int64(1)), lit(int64(35)), lit(words)))
	}
	return comp("bk.components.Flexbox", map[BloksAttributeID]*BloksTreeNode{"on_click": {&BloksTreeScript{AST: script}}},
		comp("bk.data.TextSpan", map[BloksAttributeID]*BloksTreeNode{"text": text(label)}))
}

func input() *BloksTreeComponent {
	return comp("bk.components.TextInput", map[BloksAttributeID]*BloksTreeNode{
		"type": text("number"), "on_text_change": {&BloksTreeScript{AST: call("bk.action.navigation.OpenUrl", lit("typed"))}},
	})
}

func page(parts ...*BloksTreeComponent) *BloksBundle {
	return &BloksBundle{Layout: BloksLayout{Payload: BloksPayload{Tree: &BloksTreeNode{comp("bk.components.Collection", nil, parts...)}}}}
}

// at is a browser that shows pages[state], reached from the list of ways when fromList.
func at(t *testing.T, platform types.Platform, state BrowserState, screen string, fromList bool, pages map[string]*BloksBundle) *Browser {
	t.Helper()
	b, err := NewBrowser(&BrowserConfig{Platform: platform})
	if err != nil {
		t.Fatal(err)
	}
	b.Bridge.OpenURL = func(url string) error {
		if name, ok := strings.CutPrefix(url, "to:"); ok {
			return b.Bridge.DisplayNewScreen(t.Context(), name, pages[name])
		} else if url == "ask" {
			b.ActionRPCCount++
		}
		return nil
	}
	if fromList {
		b.State = StateMFALandingPage
		if err = b.Bridge.DisplayNewScreen(t.Context(), picker, pages[picker]); err != nil {
			t.Fatal(err)
		}
	}
	b.State = StateChooseMFAPage // the approval page is only a page of its own from the list
	if err = b.Bridge.DisplayNewScreen(t.Context(), screen, pages[screen]); err != nil {
		t.Fatal(err)
	}
	if !fromList {
		b.PreviousPage, b.PreviousPageState = nil, StateUnknown
	}
	b.State = state
	return b
}

const (
	picker   = "com.bloks.www.two_step_verification.method_picker"
	smsPage  = "com.bloks.www.two_step_verification.enter_sms_code"
	codePage = "com.bloks.www.ap.two_step_verification.code_entry"
)

// A box of Meta's about the code keeps the page and asks again; upstream ended the sign-in. Any other box still ends it.
func TestHachiCodeRefusedByABoxAsksAgain(t *testing.T) {
	for _, tc := range []struct {
		box   string
		again bool
	}{
		{"The code you entered is incorrect. Try again.", true},
		{"Please check the security code and try again.", true},
		{"You've tried too many times. Please wait a few minutes.", true},
		{"Something went wrong with your session.", false},
	} {
		for _, platform := range []types.Platform{types.MessengerLiteAndroid, types.Instagram} {
			b := at(t, platform, StateSMSPageAfterSend, smsPage, false, map[string]*BloksBundle{smsPage: page(input(), button("Continue", "box:"+tc.box))})
			step, err := b.DoLoginStep(t.Context(), map[string]string{"sms_code": "000000"})
			if !tc.again {
				var dialog *DialogError
				if !errors.As(err, &dialog) || dialog.Message != tc.box {
					t.Errorf("%q: %v, %v", tc.box, step, err)
				}
				continue
			}
			if err != nil || step != nil {
				t.Fatalf("%q: %v, %v", tc.box, step, err)
			}
			if step, err = b.DoLoginStep(t.Context(), nil); err != nil || !strings.HasSuffix(step.StepID, ".sms") || b.AskedAgain() != tc.box {
				t.Errorf("%q: %v, %v, asked again for %q", tc.box, step, err, b.AskedAgain())
			}
			// Shown again with nothing sent in between, there is no reason any more.
			if _, err = b.DoLoginStep(t.Context(), nil); err != nil || b.AskedAgain() != "" {
				t.Errorf("%q: the reason stays: %q, %v", tc.box, b.AskedAgain(), err)
			}
		}
	}
}

func TestHachiAnotherWay(t *testing.T) {
	pages := func(parts ...*BloksTreeComponent) map[string]*BloksBundle {
		return map[string]*BloksBundle{picker: page(button("Text message", "to:"+smsPage)), smsPage: page(parts...)}
	}
	t.Run("the page's own button", func(t *testing.T) {
		b := at(t, types.Instagram, StateSMSPageAfterSend, smsPage, false, pages(input(), button("Try another way", "to:"+picker)))
		if !b.CanTryAnotherWay() || !b.CanResend() {
			t.Fatal("not offered")
		}
		if err := b.TryAnotherWay(t.Context()); err != nil || b.State != StateChooseMFAPage {
			t.Fatal(b.State, err)
		}
	})
	t.Run("back to the list before it", func(t *testing.T) {
		b := at(t, types.Instagram, StateSMSPage, smsPage, true, pages(input()))
		if !b.CanTryAnotherWay() {
			t.Fatal("not offered")
		}
		if err := b.TryAnotherWay(t.Context()); err != nil || b.State != StateChooseMFAPage || b.CurrentPage.Interpreter == nil {
			t.Fatal(b.State, err)
		}
		if b.CanTryAnotherWay() {
			t.Fatal("offered on the list itself")
		}
	})
	t.Run("a button that does nothing", func(t *testing.T) {
		b := at(t, types.Instagram, StateSMSPageAfterSend, smsPage, false, pages(input(), button("Try another way", "ask")))
		if err := b.TryAnotherWay(t.Context()); err == nil || b.State != StateSMSPageAfterSend {
			t.Fatal(b.State, err)
		}
	})
	t.Run("one way only", func(t *testing.T) {
		b := at(t, types.Instagram, StateSMSPageAfterSend, smsPage, true, pages(input()))
		b.onlyWay = true
		if b.CanTryAnotherWay() || !b.CanResend() {
			t.Fatal("another way is offered, or the same one is not")
		}
	})
	t.Run("nowhere to go", func(t *testing.T) {
		b := at(t, types.Instagram, StateSMSPageAfterSend, smsPage, false, pages(input()))
		if b.CanTryAnotherWay() || b.CanResend() || b.TryAnotherWay(t.Context()) == nil {
			t.Fatal("offered")
		}
	})
}

// The list says by itself whether it has one way or more.
func TestHachiOnlyWay(t *testing.T) {
	for _, ways := range [][]string{{"Text message"}, {"Text message", "Email"}} {
		var parts []*BloksTreeComponent
		for _, way := range ways {
			parts = append(parts, button(way, "to:"+smsPage))
		}
		b := at(t, types.Instagram, StateChooseMFAPage, picker, false, map[string]*BloksBundle{picker: page(parts...), smsPage: page(input())})
		if _, err := b.DoLoginStep(t.Context(), map[string]string{"mfatype": "Text message"}); err != nil {
			t.Fatal(err)
		}
		if b.State != StateSMSPage || b.CanTryAnotherWay() != (len(ways) > 1) {
			t.Errorf("%v: %s, another way %v", ways, b.State, b.CanTryAnotherWay())
		}
	}
}

func TestHachiResendCode(t *testing.T) {
	for _, tc := range []struct {
		name, does    string
		pressed, sent bool
	}{
		{"asked", "ask", true, true}, {"nothing asked", "typed", true, false}, {"a box", "box:Something went wrong", true, false}, {"no button", "", false, true},
	} {
		parts := []*BloksTreeComponent{input(), button("Continue", "ask")}
		if tc.does != "" {
			parts = append(parts, button("Get a new code", tc.does))
		}
		b := at(t, types.Instagram, StateCodeEntryPage, codePage, false, map[string]*BloksBundle{codePage: page(parts...)})
		pressed, err := b.ResendCode(t.Context())
		if pressed != tc.pressed || (err == nil) != tc.sent || b.CanResend() != tc.pressed {
			t.Errorf("%s: pressed %v, %v", tc.name, pressed, err)
		}
	}
}

// Meta's own sentence, in a box or in a refusal, is in no log line and in no error's text, for either network; the sign-in
// still finds it under the error.
func TestHachiMetasWordsStayOut(t *testing.T) {
	const words = "Synthetic sentence about Linden"
	typed := func(name string) *BloksTreeComponent {
		c := input()
		c.Attributes["html_name"] = text(name)
		return c
	}
	for _, platform := range []types.Platform{types.MessengerLiteAndroid, types.Instagram} {
		var logged bytes.Buffer
		ctx := zerolog.New(&logged).WithContext(context.Background())
		for state, step := range map[BrowserState]struct {
			page  *BloksBundle
			input map[string]string
		}{
			StateEmailPasswordPage: {page(typed("email"), typed("password"), button("Log in", "box:"+words)), map[string]string{"username": "probe@example.invalid", "password": "pw"}},
			StateSMSPageAfterSend:  {page(input(), button("Continue", "box:"+words)), map[string]string{"sms_code": "000000"}},
			StateCodeEntryPage:     {page(input(), button("Continue", "box:"+words)), map[string]string{"otp_code": "000000"}},
		} {
			b := at(t, platform, state, smsPage, false, map[string]*BloksBundle{smsPage: step.page})
			_, err := b.DoLoginStep(ctx, step.input)
			var dialog *DialogError
			if !errors.As(err, &dialog) || dialog.Message != words {
				t.Fatalf("%v %s: the cause is gone: %v", platform, state, err)
			}
			zerolog.Ctx(ctx).Error().Err(err).Msg("Login steps returned error") // as the connector does
		}
		if text := logged.String(); strings.Contains(text, "Synthetic") || !strings.Contains(text, "Got error from OTP") || !strings.Contains(text, "Got error from username") {
			t.Errorf("%v: %s", platform, text)
		}
	}
	refusal := withoutWords(CheckpointError{errors.New(words)}, StateSMSPage)
	if strings.Contains(refusal.Error(), "Synthetic") || !errors.As(refusal, &CheckpointError{}) {
		t.Error(refusal)
	}
	if plain := errors.New("unexpected new screen x"); withoutWords(plain, StateSMSPage) != plain || withoutWords(nil, StateSMSPage) != nil {
		t.Error("an error with none of Meta's words is not as it was")
	}
}

// Instagram's refusal of the credentials keeps its cause for the sign-in, and none of its words in the error.
func TestHachiRedactedErrorKeepsItsCause(t *testing.T) {
	err := browserProfile(types.Instagram).unhandledCredentialError(&DialogError{"synthetic words"}, "other", "")
	var dialog *DialogError
	if strings.Contains(err.Error(), "synthetic") || !errors.As(err, &dialog) {
		t.Fatal(err)
	}
}
