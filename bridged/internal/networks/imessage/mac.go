package imessage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// mac is what only a Mac can do, behind an interface so everything else is tested anywhere.
type mac interface {
	// send hands one text or one file to Messages. An error is a sendError: whether Messages can have taken it.
	send(ctx context.Context, to target, text, path string) error
	// convert writes a picture or a voice message in a form browsers show, and gives the new file's path.
	convert(ctx context.Context, src, dir, mime string) (string, error)
}

// target is where a message goes: the chat's id in Messages; in a one-to-one chat also the person, for when Messages
// does not find the chat by its id.
type target struct {
	guid, person string
	sms          bool // the person is written to by SMS or RCS, through the owner's iPhone
}

// sendError is a send that failed. certain: nothing was sent.
type sendError struct {
	message string
	certain bool
}

func (e *sendError) Error() string { return e.message }

type realMac struct{ home string }

// What is sent is handed over as arguments, never written into the script, so no text can become a command.
// The names are long on purpose: plain ones are AppleScript's own ("kind" cannot be set, -10006).
const sendScript = `on run argv
	set {sendHow, sendTo, sendKind, sendWhat} to {item 1 of argv, item 2 of argv, item 3 of argv, item 4 of argv}
	if sendKind is "file" then set sendWhat to (POSIX file sendWhat) as alias
	tell application "Messages"
		if sendHow is "chat" then
			send sendWhat to chat id sendTo
		else
			if sendHow is "sms" then
				send sendWhat to participant sendTo of (first account whose service type is SMS and enabled is true)
			else
				send sendWhat to participant sendTo of (first account whose service type is iMessage and enabled is true)
			end if
		end if
	end tell
end run`

// sendWait is how long Messages may take. The first send waits for the owner to answer macOS's question ("Hachi Inbox
// wants to control Messages").
const sendWait = 90 * time.Second

func (m realMac) send(ctx context.Context, to target, text, path string) error {
	kind, what := "text", text
	if path != "" {
		kind, what = "file", path
	}
	err := m.osascript(ctx, "chat", to.guid, kind, what)
	var se *sendError
	if to.person != "" && errors.As(err, &se) && se.certain && strings.Contains(se.message, chatNotFound) {
		how := "person"
		if to.sms {
			how = "sms"
		}
		err = m.osascript(ctx, how, to.person, kind, what)
	}
	return err
}

func (m realMac) osascript(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, sendWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", append([]string{"-e", sendScript}, args...)...)
	// The inbox has a home folder of its own; AppleScript wants the owner's.
	cmd.Env = append(os.Environ(), "HOME="+m.home)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return &sendError{message: "Messages did not answer. If your Mac asks whether Hachi Inbox may control Messages, choose Allow."}
	}
	return scriptError(stderr.String(), err)
}

const chatNotFound = "Messages does not have this chat"

var scriptCode = regexp.MustCompile(`\((-?\d+)\)\s*$`)

// scriptError reads osascript's last words ("… (-1743)"). They can repeat what was sent, so only the number is kept.
func scriptError(stderr string, err error) *sendError {
	code := ""
	if m := scriptCode.FindStringSubmatch(strings.TrimSpace(stderr)); m != nil {
		code = m[1]
	}
	switch code {
	case "-1743":
		return &sendError{certain: true, message: "Hachi Inbox may not control Messages. On your Mac, open System Settings > Privacy & Security > Automation and turn on Messages under Hachi Inbox."}
	case "-1728", "-1719", "-10002":
		return &sendError{certain: true, message: chatNotFound}
	case "-600", "-10810":
		return &sendError{certain: true, message: "Messages is not running on your Mac"}
	case "-609":
		// The connection broke: Messages quit, before or after it took the message.
		return &sendError{message: "Messages quit while it was asked to send"}
	case "":
		return &sendError{message: "Messages could not be asked to send: " + err.Error()}
	}
	return &sendError{message: "Messages could not send this (error " + code + ")"}
}

func (m realMac) convert(ctx context.Context, src, dir, mime string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var cmd *exec.Cmd
	var out string
	switch mime {
	case "image/jpeg":
		out = filepath.Join(dir, "picture.jpg")
		cmd = exec.CommandContext(ctx, "/usr/bin/sips", "-s", "format", "jpeg", "-s", "formatOptions", "85", src, "--out", out)
	case "audio/mp4":
		out = filepath.Join(dir, "voice.m4a")
		cmd = exec.CommandContext(ctx, "/usr/bin/afconvert", "-f", "m4af", "-d", "aac", src, out)
	default:
		return "", fmt.Errorf("no conversion to %s", mime)
	}
	if b, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("%s: %w (%d bytes of output)", filepath.Base(cmd.Path), err, len(b))
	}
	return out, nil
}

// supported: Messages is on this computer.
func supported() bool { return runtime.GOOS == "darwin" }
