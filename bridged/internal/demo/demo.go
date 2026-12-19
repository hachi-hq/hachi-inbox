// Package demo is the Demo chat app: a few made-up chats with made-up people, for an inbox nobody's real
// accounts are in (Apple's beta reviewers, 2026-11-13). It is the scripted test network (fakenet) under the
// name "demo": on its first start it signs in by itself and writes its chats; a message sent in one gets an
// answer a moment later. Nothing leaves the process. It runs only in an inbox whose data directory holds the
// file MarkerFile (Enabled), which only an operator on the server can put there: no setting, flag or page
// turns it on, and --networks does not know it.
package demo

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"time"

	"github.com/rs/zerolog"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/fakenet"
)

// MarkerFile, in the data directory, turns the Demo chat app on for that inbox.
const MarkerFile = "demo-network"

// Name is the network's name (bridge local-demo); DisplayName is how chats and accounts show it.
const (
	Name        = "demo"
	DisplayName = "Demo"
	loginID     = "demo"
)

// Enabled: the data directory holds MarkerFile (a regular file).
func Enabled(dataDir string) bool {
	st, err := os.Stat(filepath.Join(dataDir, MarkerFile))
	return err == nil && st.Mode().IsRegular()
}

// replyAfter: how long the other person takes to answer a message sent in a demo chat.
var replyAfter = 2 * time.Second

// seedTries: how many times (a second apart) the first start tries to sign in and write the chats while the
// bridge is still coming up.
const seedTries = 60

// Network is the Demo chat app's registry entry.
func Network(log zerolog.Logger) bridges.Network {
	d := &demoApp{c: fakenet.NewNamed(Name, DisplayName), log: log.With().Str("network", Name).Logger()}
	d.c.SetAfterStart(d.seed)
	d.c.SetOnSent(d.answer)
	return fakenet.Network(d.c)
}

type demoApp struct {
	c   *fakenet.Connector
	log zerolog.Logger
}

type line struct {
	from string // a person's ID, or "me"
	text string
	pic  bool
	ago  time.Duration
}

type script struct {
	id, title string
	group     bool
	people    []fakenet.Participant
	lines     []line
	// answer is what the first person says to a message sent in the chat.
	answer string
}

// The chats read like a real person's inbox (2026-12-10: casual names and handles, lowercase texts, a link, groups
// with an emoji in their name). Nobody has a picture: the inbox shows their initials.
var maya = fakenet.Participant{ID: "maya", Name: "maya"}
var alex = fakenet.Participant{ID: "alex", Name: "Alex R."}
var sam = fakenet.Participant{ID: "sam", Name: "sam"}
var priya = fakenet.Participant{ID: "priya", Name: "Priya S."}
var leo = fakenet.Participant{ID: "leo", Name: "leo 林"}

var chats = []script{
	{id: "demo-maya", title: "maya", people: []fakenet.Participant{maya}, answer: "sounds good, see you friday!", lines: []line{
		{from: "maya", text: "are we still on for lunch friday?", ago: 26 * time.Hour},
		{from: "me", text: "yes! 12:30 at the usual place?", ago: 25 * time.Hour},
		{from: "maya", text: "perfect. look what i found at the market this morning", ago: 50 * time.Minute},
		{from: "maya", pic: true, text: "market.png", ago: 49 * time.Minute},
		{from: "maya", text: "want me to grab you some?", ago: 48 * time.Minute},
	}},
	{id: "demo-hike", title: "weekend hike 🥾", group: true, people: []fakenet.Participant{sam, priya, leo}, answer: "nice, adding you to the list", lines: []line{
		{from: "sam", text: "trail's open again, who's in for saturday?", ago: 5 * time.Hour},
		{from: "priya", text: "me! what time are we leaving?", ago: 4*time.Hour + 30*time.Minute},
		{from: "sam", text: "8:00 from the parking lot. bring water and a jacket, it gets windy at the top", ago: 4 * time.Hour},
		{from: "leo", text: "i can drive two people", ago: 3 * time.Hour},
	}},
	{id: "demo-alex", title: "Alex R.", people: []fakenet.Participant{alex}, answer: "great, thanks! i'll send notes after", lines: []line{
		{from: "me", text: "thanks for the intro yesterday!", ago: 30 * time.Hour},
		{from: "alex", text: "of course! could you look over the slides before monday? https://slides.example/d/q4-plan", ago: 2 * time.Hour},
		{from: "alex", text: "no rush, anytime this weekend is fine", ago: 2 * time.Hour},
	}},
	{id: "demo-book", title: "book club 📚", group: true, people: []fakenet.Participant{priya, maya, leo}, answer: "love that idea!", lines: []line{
		{from: "priya", text: "next pick: a short one this time? we all ran out of time last month", ago: 52 * time.Hour},
		{from: "leo", text: "agreed. something under 250 pages", ago: 51 * time.Hour},
		{from: "maya", text: "i'll bring snacks to the next one", ago: 50 * time.Hour},
	}},
}

func (d *demoApp) seed() {
	ctx := d.c.Bridge.BackgroundCtx
	var err error
	for i := 0; i < seedTries; i++ {
		if err = d.trySeed(ctx); err == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	d.log.Warn().Err(err).Msg("The Demo chat app could not write its chats")
}

func (d *demoApp) trySeed(ctx context.Context) error {
	if !d.c.LoggedIn() {
		if err := d.c.LogIn(ctx, loginID, "Demo"); err != nil {
			return err
		}
	}
	// Written once: a restart keeps them (and whatever the owner did with them).
	if len(d.c.Chats()) > 0 {
		return nil
	}
	now := time.Now()
	for _, s := range chats {
		if _, err := d.c.CreateChat(ctx, "", s.id, s.title, s.group, s.people); err != nil {
			return err
		}
		for _, l := range s.lines {
			in := fakenet.Incoming{ChatID: s.id, SenderID: l.from, Text: l.text, TS: now.Add(-l.ago)}
			if l.pic {
				in.Attachment = &fakenet.Attachment{Mime: "image/png", Name: l.text, Base64: picture()}
			}
			if _, _, err := d.c.Receive(ctx, in); err != nil {
				return err
			}
		}
	}
	d.log.Info().Int("chats", len(chats)).Msg("The Demo chat app wrote its chats")
	return nil
}

// answer: a message sent in a demo chat gets its chat's answer from the first person, replyAfter later.
func (d *demoApp) answer(s fakenet.Sent) {
	for _, sc := range chats {
		if sc.id != s.PortalID {
			continue
		}
		ctx := d.c.Bridge.BackgroundCtx
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(replyAfter):
			}
			if _, _, err := d.c.Receive(ctx, fakenet.Incoming{ChatID: sc.id, SenderID: sc.people[0].ID, Text: sc.answer}); err != nil && !errors.Is(err, context.Canceled) {
				d.log.Warn().Err(err).Msg("A demo chat's answer was not delivered")
			}
		}()
		return
	}
}

// picture is a small made-up photo: a warm gradient with a few round "fruits" (no file shipped, no one's picture).
func picture() string {
	const w, h = 480, 360
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(240 - y/6), G: uint8(170 + x/12), B: uint8(110 + y/8), A: 255})
		}
	}
	for _, f := range []struct {
		x, y, r int
		c       color.RGBA
	}{{140, 200, 60, color.RGBA{214, 48, 49, 255}}, {260, 180, 70, color.RGBA{253, 150, 68, 255}}, {360, 220, 55, color.RGBA{106, 176, 76, 255}}} {
		for y := f.y - f.r; y <= f.y+f.r; y++ {
			for x := f.x - f.r; x <= f.x+f.r; x++ {
				if (x-f.x)*(x-f.x)+(y-f.y)*(y-f.y) <= f.r*f.r {
					img.Set(x, y, f.c)
				}
			}
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return base64.StdEncoding.EncodeToString(b.Bytes())
}
