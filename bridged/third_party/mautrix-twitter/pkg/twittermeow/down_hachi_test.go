package twittermeow

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow/cookies"
)

// XChatDown is true only while the socket's loop runs without a connection: not before it starts (an inbox import
// goes first, with the login CONNECTED already), nor after it stops.
func TestHachiXChatDown(t *testing.T) {
	c := NewClient(cookies.NewCookies(nil), nil, zerolog.Nop())
	if c.XChatDown() || (*Client)(nil).XChatDown() {
		t.Error("down before it was started")
	}
	c.xchat.tokenProvider = func(context.Context, bool) (string, error) { return "", errors.New("the proxy is dead") }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	go func() { _ = c.StartXChatWebsocket(ctx); close(stopped) }()
	wait := func(want bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); c.XChatDown() != want; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("down is not %v", want)
			}
		}
	}
	wait(true)
	cancel()
	<-stopped
	wait(false)
}
