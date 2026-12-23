// Hachi patch (not upstream): the check that asks for a code, sent as an SDUI screen and not as a /checkpoint/ page
// (task #570). Upstream reads only the in-app approval's screen (login_app_challenge.go). First seen
// 2026-12-22, on dev: EmailPinChallengeScreenData, after a password sign-in from a place LinkedIn did not know.
//
// Every one of these screens carries the request that answers it (verifyChallengeRequest) and names the fields that go
// with it. The code is put in the field for it, the other fields go back with the value the screen gave them.

package linkedingo

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strings"

	"github.com/rs/zerolog"
)

const challengeScreenPrefix = "com.linkedin.sdui.flagshipnav.trustinterventions."

// codeChallenge is a check that wants a code, as an SDUI screen.
type codeChallenge struct {
	kind       PasswordCheckpointKind
	screen     map[string]any
	completion map[string]any
	pageKey    string
	verify     map[string]any
	defaults   map[string]map[string]any // by the state's key: its value as the screen set it
}

// findChallengeScreen is the check's screen among a sign-in answer's actions, whichever check it is.
func findChallengeScreen(actions []any) map[string]any {
	for _, item := range actions {
		wrapper := object(item)
		screen := object(object(object(wrapper["value"])["content"])["screen"])
		id, _ := screen["screenId"].(string)
		flowData := object(object(object(screen["requestedArguments"])["payload"])["flowData"])
		if wrapper["$type"] == "proto.sdui.actions.core.Navigate" && strings.HasPrefix(id, challengeScreenPrefix) && isInlineText(flowData["challengeId"]) {
			return screen
		}
	}
	return nil
}

func screenName(screen map[string]any) string {
	id, _ := screen["screenId"].(string)
	return strings.TrimPrefix(id, challengeScreenPrefix)
}

// newCodeChallenge is nil for a screen that does not ask for a code.
func newCodeChallenge(screen, completion map[string]any) *codeChallenge {
	var kind PasswordCheckpointKind
	switch name := strings.ToLower(screenName(screen)); {
	case strings.HasPrefix(name, "emailpin"):
		kind = PasswordCheckpointEmail
	case strings.HasPrefix(name, "smspin"), strings.HasPrefix(name, "phonepin"):
		kind = PasswordCheckpointSMS
	default:
		return nil
	}
	challengeID := object(object(object(screen["requestedArguments"])["payload"])["flowData"])["challengeId"]
	if object(object(completion["requestedArguments"])["payload"])["challengeId"] != challengeID {
		return nil
	}
	pageKey, _ := screen["pageKey"].(string)
	return &codeChallenge{kind: kind, screen: screen, completion: completion, pageKey: pageKey}
}

func stateKey(value any) string {
	key := object(object(object(value)["key"])["value"])
	id, _ := key["id"].(string)
	if key["$case"] != "id" {
		return ""
	}
	return id
}

// findModelStates keeps the values a screen starts its fields with.
func findModelStates(value any, out map[string]map[string]any, depth int) {
	if depth > 100 {
		return
	}
	switch value := value.(type) {
	case map[string]any:
		if states, ok := value["modelStates"].([]any); ok {
			for _, state := range states {
				if id := stateKey(object(state)["key"]); id != "" {
					out[id] = object(object(state)["value"])
				}
			}
		}
		for _, child := range value {
			findModelStates(child, out, depth+1)
		}
	case []any:
		for _, child := range value {
			findModelStates(child, out, depth+1)
		}
	}
}

// states are the fields the check's request wants, with the code in the one for it. False when that one can't be told.
func (c *codeChallenge) states(code string) ([]any, bool) {
	requested, _ := object(c.verify["requestedArguments"])["requestedStateKeys"].([]any)
	var ids, texts, named []string
	for _, item := range requested {
		id := stateKey(item)
		if id == "" {
			return nil, false
		}
		ids = append(ids, id)
		value, known := c.defaults[id]
		if text, _ := value["stringValue"].(string); known && (value["$case"] != "stringValue" || text != "") {
			continue
		}
		texts = append(texts, id)
		if name := strings.ToLower(id); strings.Contains(name, "pin") || strings.Contains(name, "code") {
			named = append(named, id)
		}
	}
	if len(named) != 1 {
		named = texts
	}
	if len(named) != 1 {
		return nil, false
	}
	states := make([]any, 0, len(ids))
	for _, id := range ids {
		kind, _ := c.defaults[id]["$case"].(string)
		value := c.defaults[id][kind]
		if id == named[0] {
			kind, value = "stringValue", code
		} else if kind == "" {
			return nil, false
		}
		states = append(states, map[string]any{
			"key":               id,
			"namespace":         "MemoryNamespace",
			"value":             value,
			"originalProtoCase": kind,
			"protoKey": map[string]any{
				"$type": "proto.sdui.Key",
				"value": map[string]any{"$case": "id", "id": id},
			},
		})
	}
	return states, true
}

func (c *PasswordCheckpoint) codeHeaders() http.Header {
	return c.client.rscHeaders(c.headers, c.path, c.code.pageKey)
}

// openCodeChallenge loads the check's screen, as the web page does when it is told to show it.
func (c *PasswordCheckpoint) openCodeChallenge(ctx context.Context) error {
	const stage = "code_challenge"
	headers := c.codeHeaders()
	screenID, _ := c.code.screen["screenId"].(string)
	args := maps.Clone(object(c.code.screen["requestedArguments"]))
	args["states"], args["screenId"], args["knownTemplateIds"] = []any{}, screenID, []string{}
	body, err := json.Marshal(map[string]any{"clientArguments": args, "isModal": true})
	if err != nil || headers == nil {
		return &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: stage}
	}
	path := "/flagship-web/rsc-action/actions/navigation?screenId=" + screenID + "&sduiid=" + screenID
	data, resp, err := c.client.request(ctx, stage, http.MethodPost, path, body, headers)
	if err != nil {
		return err
	}
	c.code.defaults = map[string]map[string]any{}
	var shown map[string]any
	visitFlightRows(data, func(_ string, value any) {
		if c.code.verify == nil {
			c.code.verify = findServerRequest(value, appChallengeVerifyRequest, 0)
		}
		if shown == nil {
			shown = findServerRequest(value, appChallengeShownRequest, 0)
		}
		findModelStates(value, c.code.defaults, 0)
	})
	if _, ok := c.code.states("000000"); resp.StatusCode != http.StatusOK || !ok {
		return &PasswordLoginError{Kind: PasswordLoginBadResponse, Stage: stage, Status: resp.StatusCode}
	}
	if shown != nil {
		if _, _, err = c.sendChallengeRequest(ctx, "code_challenge_shown", shown, []any{}); ctx.Err() != nil {
			return context.Cause(ctx)
		} else if err != nil {
			zerolog.Ctx(ctx).Debug().Err(err).Msg("Failed to record LinkedIn code challenge as shown")
		}
	}
	return nil
}

func (c *PasswordCheckpoint) sendChallengeRequest(ctx context.Context, stage string, action map[string]any, states []any) ([]byte, *http.Response, error) {
	screenID, _ := c.code.screen["screenId"].(string)
	body, err := marshalLoginAction(action, states, screenID)
	if err != nil {
		return nil, nil, &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: stage}
	}
	defer clear(body)
	requestID, _ := action["requestId"].(string)
	return c.client.request(ctx, stage, http.MethodPost, serverRequestPath(requestID), body, c.codeHeaders())
}

func (c *PasswordCheckpoint) submitChallengeCode(ctx context.Context, code string) (*PasswordLoginSession, error) {
	stage := "verify_" + string(c.code.kind)
	states, ok := c.code.states(code)
	if !ok {
		return nil, &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: stage}
	}
	data, resp, err := c.sendChallengeRequest(ctx, stage, c.code.verify, states)
	if err != nil {
		return nil, err
	}
	response := serverResponse(data)
	if resp.StatusCode != http.StatusOK {
		return nil, &PasswordLoginError{Kind: PasswordLoginBadResponse, Stage: stage, Status: resp.StatusCode}
	}
	if response != nil && hasStringValue(response, "Resolved", 0) {
		body, err := marshalLoginAction(c.code.completion, []any{}, "com.linkedin.sdui.flagshipnav.login.Login")
		if err != nil {
			return nil, &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: "code_complete"}
		}
		return c.client.postAuthentication(ctx, passwordAuthenticationRequest, body, c.headers, "code_complete", c.path)
	}
	actions, _ := object(object(response["response"])["completionAction"])["actions"].([]any)
	if next := findChallengeScreen(actions); next != nil {
		// The code was taken and LinkedIn wants one more check.
		return nil, c.client.challengeScreenError(ctx, next, c.code.completion, c.headers, stage, c.path, resp.StatusCode)
	}
	// The same screen stays, with a sentence about the code on it.
	return nil, &PasswordLoginError{Kind: PasswordLoginRejected, Stage: string(c.code.kind) + "_code", Status: resp.StatusCode, checkpoint: c}
}

// challengeScreenError is the check a screen asks for: one that takes a code when that is what it is, and otherwise one
// of no kind, which the sign-in answers with "LinkedIn wants a check on its own website".
func (c *PasswordLoginClient) challengeScreenError(ctx context.Context, screen, completion map[string]any, headers http.Header, stage, path string, status int) error {
	checkpoint := &PasswordCheckpoint{client: c, path: path, headers: headers, screenName: screenName(screen)}
	if checkpoint.code = newCodeChallenge(screen, completion); checkpoint.code != nil {
		if err := checkpoint.openCodeChallenge(ctx); err != nil {
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			zerolog.Ctx(ctx).Warn().Err(err).Str("screen", checkpoint.screenName).Msg("LinkedIn code challenge could not be read")
			checkpoint.code, checkpoint.loadErr = nil, err
		}
	} else {
		zerolog.Ctx(ctx).Warn().Str("screen", checkpoint.screenName).Msg("LinkedIn asks for a check this sign-in cannot do")
	}
	return &PasswordLoginError{Kind: PasswordLoginChallenge, Stage: stage, Status: status, checkpoint: checkpoint}
}
