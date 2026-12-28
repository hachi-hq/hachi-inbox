package imessage

import (
	"strings"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
)

// Tapbacks (message.associated_message_type): 2000-2005 the six old ones, 2006 any emoji, 2007 a sticker;
// a thousand more takes it back.
var tapbacks = map[int64]string{2000: "❤️", 2001: "👍", 2002: "👎", 2003: "😂", 2004: "‼️", 2005: "❓"}

// pollVote is an answer in a poll (associated_message_type): the poll shows it, not the chat.
const pollVote = 4000

// stickerOn is a sticker put on a message (associated_message_type).
const stickerOn = 1000

func (r *row) isTapback() bool { return r.AssocType >= 2000 && r.AssocType < 4000 }

// timed: the owner wrote it to go later (Send Later), and it has not gone.
func (r *row) timed() bool { return r.Schedule != 0 && !r.Sent && !r.Delivered }

// tapback is a reaction's emoji (a picture frame for a sticker) and whether it was taken back.
func (r *row) tapback() (emoji string, removed bool) {
	t := r.AssocType
	if removed = t >= 3000; removed {
		t -= 1000
	}
	switch t {
	case 2006:
		return r.AssocEmoji, removed
	case 2007:
		return "🖼️", removed
	}
	return tapbacks[t], removed
}

// target is the message a tapback is on: "p:0/GUID" (a part of it), "bp:GUID" (its link) or "GUID".
func (r *row) target() string {
	g := r.AssocGUID
	if i := strings.LastIndexByte(g, '/'); i >= 0 {
		return g[i+1:]
	}
	return strings.TrimPrefix(g, "bp:")
}

// groupEvent: someone joined, left, the group was named, and the like (item_type): a line in the chat, which is read again.
func (r *row) groupEvent() bool { return r.ItemType != 0 }

const linkBalloon = "com.apple.messages.URLBalloonProvider"

// appMessage is what a message made with an iMessage app (a game, Apple Cash, a poll) says here, where it has no words.
const appMessage = "Sent with an iMessage app. Open Messages to see it."

// textPart is the part of a message that holds its words; its files are "f0", "f1"…
const textPart = networkid.PartID("")

const pollBalloon = "com.apple.messages.Polls"

// fileAway is what a message says here when its files never came to this Mac's Messages.
const fileAway = "A file that is not on this Mac yet. Open Messages to see it."

// words are a message's text to show; "" when it has none (files only, or unsent).
func (cl *Client) words(r *row, files int) string {
	t := r.Text
	if t == "" && r.Edited > 0 {
		return ""
	}
	if strings.Contains(t, "$(kIMTranscriptPlugin") {
		// An app's own line ("$(…Sender…) moved"): Messages puts the names in when it shows it.
		from, to := cl.called(r.Handle), "you"
		if r.FromMe {
			from, to = "You", "them"
			if r.Style == styleDM {
				to = cl.called(normalHandle(r.Chat))
			}
		}
		t = strings.NewReplacer("$(kIMTranscriptPluginBreadcrumbTextSenderIdentifier)", from, "$(kIMTranscriptPluginBreadcrumbTextReceiverIdentifier)", to).Replace(t)
	}
	if r.Subject != "" {
		t = strings.TrimSpace(r.Subject + "\n" + t)
	}
	switch {
	case t != "" || files > 0:
	case strings.Contains(r.Balloon, pollBalloon):
		return "Sent a poll. Open Messages to see it."
	case r.Balloon != "" && r.Balloon != linkBalloon:
		return appMessage
	case r.HasFiles && r.Balloon == "":
		return fileAway
	}
	return t
}

// called is what a line calls someone: their name in Contacts, or their address.
func (cl *Client) called(handle string) string {
	if handle == "" {
		return "Someone"
	}
	return *cl.userInfo(handle).Name
}

// note is the line a group event shows, or "" when there is nothing to say.
func (cl *Client) note(r *row) string {
	who := "You"
	if !r.FromMe {
		who = cl.called(r.Handle)
	}
	other := cl.called(r.Other)
	switch r.ItemType {
	case 1:
		if r.GroupDid == 1 {
			return who + " removed " + other + " from the conversation"
		}
		return who + " added " + other + " to the conversation"
	case 2:
		if r.GroupTitle == "" {
			return who + " removed the name from the conversation"
		}
		return who + " named the conversation “" + r.GroupTitle + "”"
	case 3:
		switch r.GroupDid {
		case 0:
			return who + " left the conversation"
		case 1:
			return who + " changed the group photo"
		case 2:
			return who + " removed the group photo"
		case 3, 4:
			return who + " changed the background"
		case 6:
			return who + " removed the background"
		}
	case 4:
		if r.Stopped {
			return who + " stopped sharing location"
		}
		return who + " started sharing location"
	case 5:
		return who + " kept an audio message"
	case 6:
		return "FaceTime call"
	}
	return ""
}

// convert makes the bridge's message: its files, then its words, as Messages stacks them. uri gives a file's address.
// Nil when there is nothing to show.
func (cl *Client) convert(r *row, files []*file, uri func(*file) (string, error)) (*bridgev2.ConvertedMessage, error) {
	out := &bridgev2.ConvertedMessage{}
	if r.ReplyTo != "" {
		out.ReplyTo = &networkid.MessageOptionalPartID{MessageID: networkid.MessageID(r.ReplyTo)}
	}
	if r.groupEvent() {
		t := cl.note(r)
		if t == "" {
			return nil, nil
		}
		out.Parts = []*bridgev2.ConvertedMessagePart{{ID: textPart, Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgNotice, Body: t}}}
		return out, nil
	}
	if r.AssocType == stickerOn && r.ReplyTo == "" && r.target() != "" {
		out.ReplyTo = &networkid.MessageOptionalPartID{MessageID: networkid.MessageID(r.target())}
	}
	for i, f := range files {
		u, err := uri(f)
		if err != nil {
			return nil, err
		}
		mime, name := f.shown()
		c := &event.MessageEventContent{MsgType: event.MsgFile, Body: name, FileName: name, Info: &event.FileInfo{MimeType: mime, Size: int(f.Size)}}
		if mime != f.Mime {
			c.Info.Size = 0 // converted when it is read: its size is not known yet
		}
		c.URL = contentURI(u)
		switch {
		case strings.HasPrefix(mime, "image/"):
			c.MsgType = event.MsgImage
		case strings.HasPrefix(mime, "video/"):
			c.MsgType = event.MsgVideo
		case strings.HasPrefix(mime, "audio/"):
			c.MsgType = event.MsgAudio
			if r.Audio {
				c.MSC3245Voice = &event.MSC3245Voice{}
			}
		}
		out.Parts = append(out.Parts, &bridgev2.ConvertedMessagePart{ID: filePart(i), Type: event.EventMessage, Content: c})
	}
	if t := cl.words(r, len(files)); t != "" {
		out.Parts = append(out.Parts, &bridgev2.ConvertedMessagePart{ID: textPart, Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgText, Body: t}})
	}
	if len(out.Parts) == 0 {
		return nil, nil
	}
	return out, nil
}
