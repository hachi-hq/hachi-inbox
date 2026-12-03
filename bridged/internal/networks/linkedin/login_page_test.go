package linkedin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
)

// The password action as LinkedIn's login page carries it: one Flight row, with an apostrophe and an
// accented letter so the quoted form has escapes to read.
const loginRow = `1:{"requestId":"com.linkedin.sdui.requests.login.authenticate","label":"Don't stay signed out, café","requestedArguments":{"payload":{"authenticationType":"AuthenticationType_PASSWORD","isLoginWithProfile":false,` +
	`"rememberMeOptInCheckboxState":{"key":"r","namespace":"MemoryNamespace"},"apfc":{"key":"a","namespace":"MemoryNamespace"},` +
	`"identifier":{"key":"i","namespace":"MemoryNamespace"},"password":{"key":"p","namespace":"MemoryNamespace"}}}}` + "\n"

// jsSingleQuoted writes s as LinkedIn's single-quoted form does: \n, \' and \uXXXX escapes.
func jsSingleQuoted(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\'':
			b.WriteString(`\'`)
		case r == '\\':
			b.WriteString(`\\`)
		case r > 0x7e:
			b.WriteString(`é`) // the only non-ASCII letter in loginRow
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

type loginPage struct {
	page   string
	posted *bool
}

func (l loginPage) RoundTrip(req *http.Request) (*http.Response, error) {
	h := http.Header{}
	if req.Method == http.MethodGet {
		h.Set("Set-Cookie", `JSESSIONID="ajax:1"; Path=/`)
		h.Set("X-Li-Application-Version", "1.0")
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(l.page)), Request: req}, nil
	}
	body, _ := io.ReadAll(req.Body)
	if bytes.Contains(body, []byte(`"value":"probe@example.invalid"`)) {
		*l.posted = true
	}
	return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
}

// LinkedIn writes window.__como_rehydration__ as JSON strings on some page loads and as single-quoted
// JavaScript strings on others (2026-11-21); both must reach the password submit.
func TestPasswordLoginReadsBothRehydrationForms(t *testing.T) {
	jsonChunk, _ := json.Marshal(loginRow)
	for name, array := range map[string]string{
		"json":          "[ " + string(jsonChunk) + " ]",
		"single-quoted": "[ " + jsSingleQuoted(loginRow) + " ]",
	} {
		t.Run(name, func(t *testing.T) {
			page := `<html><head><script type="text/javascript" id="rehydrate-data">window.__como_rehydration__ = ` + array + `</script></head></html>`
			posted := false
			c := linkedingo.NewPasswordLoginClient(&http.Client{Transport: loginPage{page, &posted}})
			_, err := c.Login(context.Background(), "probe@example.invalid", "pw")
			var le *linkedingo.PasswordLoginError
			if !errors.As(err, &le) || le.Stage != "authenticate" {
				t.Fatalf("Login error = %v, want one at the authenticate stage (the page read)", err)
			}
			if !posted {
				t.Fatal("the email was not submitted")
			}
		})
	}
}
