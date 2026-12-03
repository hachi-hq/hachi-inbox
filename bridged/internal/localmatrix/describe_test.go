package localmatrix

import (
	"testing"

	"maunium.net/go/mautrix/event"
)

func TestDescribe(t *testing.T) {
	cases := []struct {
		name     string
		evtType  event.Type
		c        event.MessageEventContent
		typ, txt string
	}{
		{"text", event.EventMessage, event.MessageEventContent{MsgType: event.MsgText, Body: "hi"}, "TEXT", "hi"},
		{"notice", event.EventMessage, event.MessageEventContent{MsgType: event.MsgNotice, Body: "missed call"}, "NOTICE", "missed call"},
		{"image, no caption", event.EventMessage, event.MessageEventContent{MsgType: event.MsgImage, Body: "a.jpg"}, "IMAGE", ""},
		{"image, caption", event.EventMessage, event.MessageEventContent{MsgType: event.MsgImage, Body: "look", FileName: "a.jpg"}, "IMAGE", "look"},
		{"voice", event.EventMessage, event.MessageEventContent{MsgType: event.MsgAudio, Body: "v.ogg", MSC3245Voice: &event.MSC3245Voice{}}, "VOICE", ""},
		{"audio", event.EventMessage, event.MessageEventContent{MsgType: event.MsgAudio, Body: "s.mp3"}, "AUDIO", ""},
		{"file", event.EventMessage, event.MessageEventContent{MsgType: event.MsgFile, Body: "x.pdf", FileName: "x.pdf"}, "FILE", ""},
		{"location", event.EventMessage, event.MessageEventContent{MsgType: event.MsgLocation, Body: "Here"}, "LOCATION", "Here"},
		{"sticker", event.EventSticker, event.MessageEventContent{Body: "😀"}, "STICKER", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			typ, txt := Describe(c.evtType, &c.c)
			if typ != c.typ || txt != c.txt {
				t.Fatalf("got %s %q, want %s %q", typ, txt, c.typ, c.txt)
			}
		})
	}
}
