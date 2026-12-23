// Hachi patch (not upstream): what a sign-in needs to know of LinkedIn's check pages beyond the four checks upstream reads
// (task:570): the recovery-code form of the authenticator page, what a page upstream cannot do asks for,
// and why a page did not load. Only a page's structure and its headings are looked at; nothing of it is kept or logged.

package linkedingo

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// PasswordCheckpointPage is what a check page that is none of the PasswordCheckpointKinds wants, as far as it can be told.
type PasswordCheckpointPage string

const (
	PasswordCheckpointPageOther      PasswordCheckpointPage = ""
	PasswordCheckpointPageCaptcha    PasswordCheckpointPage = "captcha"
	PasswordCheckpointPageRestricted PasswordCheckpointPage = "restricted"
)

func eachElement(body []byte, visit func(*html.Node)) {
	root, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return
	}
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode {
			visit(node)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
}

func nodeText(node *html.Node) string {
	if node.Type == html.TextNode {
		return node.Data
	}
	var text strings.Builder
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		text.WriteString(nodeText(child))
	}
	return text.String()
}

// Page says what the page asks for. A guess from its ids and (English: the sign-in asks for English) headings: the real
// pages were never seen by this code, so PasswordCheckpointPageOther only means that neither was recognized.
func (c *PasswordCheckpoint) Page() PasswordCheckpointPage {
	// A check sent as a screen says what it is by its name (login_code_challenge_hachi.go).
	switch name := strings.ToLower(c.screenName); {
	case strings.Contains(name, "captcha"):
		return PasswordCheckpointPageCaptcha
	case strings.Contains(name, "restrict"):
		return PasswordCheckpointPageRestricted
	}
	page := PasswordCheckpointPageOther
	eachElement(c.page, func(node *html.Node) {
		switch node.Data {
		case "title", "h1", "h2":
			if text := strings.ToLower(nodeText(node)); strings.Contains(text, "account") && strings.Contains(text, "restricted") {
				page = PasswordCheckpointPageRestricted
			}
		case "form", "iframe", "div", "code", "input":
			about := strings.ToLower(checkpointAttr(node, "id"))
			if node.Data == "iframe" {
				about += " " + strings.ToLower(checkpointAttr(node, "src"))
			}
			if page == PasswordCheckpointPageOther && (strings.Contains(about, "captcha") || strings.Contains(about, "arkoselabs")) {
				page = PasswordCheckpointPageCaptcha
			}
		}
	})
	return page
}

// LoadError is why the check's page could not be read, nil when it was.
func (c *PasswordCheckpoint) LoadError() error { return c.loadErr }

// recoveryForm is the authenticator page's second form, for one of the codes the person saved: its field is the one input
// that is not hidden. Nil when the page has none, or one of another shape.
func (c *PasswordCheckpoint) recoveryForm() (form *passwordCheckpointForm, field string) {
	var node *html.Node
	eachElement(c.page, func(n *html.Node) {
		if n.Data == "form" && checkpointAttr(n, "id") == "two-step-challenge-recovery-code" && checkpointAttr(n, "action") == "/checkpoint/challenge/verifyCode" &&
			strings.EqualFold(checkpointAttr(n, "method"), "post") {
			node = n
		}
	})
	if node == nil {
		return nil, ""
	}
	form = &passwordCheckpointForm{kind: PasswordCheckpointTOTP, action: checkpointAttr(node, "action"), fields: make(url.Values)}
	var typed []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "input" {
			name := checkpointAttr(n, "name")
			switch strings.ToLower(checkpointAttr(n, "type")) {
			case "hidden":
				if name != "" {
					form.fields.Add(name, checkpointAttr(n, "value"))
				}
			case "submit", "button", "image", "reset", "checkbox", "radio":
			default:
				typed = append(typed, name)
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	if form.fields.Get("csrfToken") == "" || len(typed) != 1 || typed[0] == "" {
		return nil, ""
	}
	return form, typed[0]
}

// CanUseRecoveryCode says the page also takes a recovery code.
func (c *PasswordCheckpoint) CanUseRecoveryCode() bool {
	form, _ := c.recoveryForm()
	return form != nil
}

// SubmitRecoveryCode sends one of the person's saved codes with the page's own form for them. A refused one is
// PasswordLoginRejected at "recovery_code", and another can be sent.
func (c *PasswordCheckpoint) SubmitRecoveryCode(ctx context.Context, code string) (*PasswordLoginSession, error) {
	form, field := c.recoveryForm()
	if form == nil {
		return nil, &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: "recovery_code"}
	}
	before := c.form
	c.form = form
	form.fields.Set(field, strings.TrimSpace(code))
	session, err := c.submitForm(ctx, form.fields)
	if c.form == form {
		c.form = before // no page came back: the one from before still stands
		return session, err
	}
	if loginErr, ok := err.(*PasswordLoginError); ok && c.CanUseRecoveryCode() &&
		(loginErr.Kind == PasswordLoginChallenge || loginErr.Kind == PasswordLoginRejected) && loginErr.Status < http.StatusInternalServerError {
		// The authenticator page once more, with or without its other form: that code was not taken.
		return nil, &PasswordLoginError{Kind: PasswordLoginRejected, Stage: "recovery_code", Status: loginErr.Status, checkpoint: c}
	}
	return session, err
}
