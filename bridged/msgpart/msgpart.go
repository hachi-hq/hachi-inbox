// Package msgpart is what a converter says about a message beyond its words: the extra Key of a message part, in exactly the
// shape of MessageItem.content (protocol/src/message-content.ts). The converters in third_party and in internal/networks
// write it, internal/views reads it. testdata/content.json holds the two shapes together.
package msgpart

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
)

// Key is the extra of a part that carries its Content.
const Key = "im.hachi.content"

// Kind is what a message is, when its words alone do not say it.
type Kind string

const (
	Call              Kind = "call"
	VideoCall         Kind = "video_call"
	CallMissed        Kind = "call_missed"
	VideoCallMissed   Kind = "video_call_missed"
	GroupCall         Kind = "group_call"
	CallStarted       Kind = "call_started"
	VideoCallStarted  Kind = "video_call_started"
	TimerOn           Kind = "timer_on"
	TimerOff          Kind = "timer_off"
	Screenshot        Kind = "screenshot"
	ViewOpened        Kind = "view_opened"
	Pinned            Kind = "pinned"
	JoinedApp         Kind = "joined_app"
	Payment           Kind = "payment"
	PaymentRequest    Kind = "payment_request"
	PaymentInvite     Kind = "payment_invite"
	PaymentDeclined   Kind = "payment_declined"
	PaymentCancelled  Kind = "payment_cancelled"
	PaymentDone       Kind = "payment_done"
	PaymentFailed     Kind = "payment_failed"
	Money             Kind = "money"
	Invoice           Kind = "invoice"
	Order             Kind = "order"
	Product           Kind = "product"
	Gift              Kind = "gift"
	Giveaway          Kind = "giveaway"
	GiveawayResult    Kind = "giveaway_result"
	PaidMedia         Kind = "paid_media"
	Ad                Kind = "ad"
	Poll              Kind = "poll"
	Quiz              Kind = "quiz"
	PollResult        Kind = "poll_result"
	Checklist         Kind = "checklist"
	Event             Kind = "event"
	CallScheduled     Kind = "call_scheduled"
	Contact           Kind = "contact"
	Job               Kind = "job"
	Profile           Kind = "profile"
	Company           Kind = "company"
	Song              Kind = "song"
	Live              Kind = "live"
	LiveLocation      Kind = "live_location"
	StickerPack       Kind = "sticker_pack"
	GroupInvite       Kind = "group_invite"
	AdminInvite       Kind = "admin_invite"
	LocationRequest   Kind = "location_request"
	PhoneRequest      Kind = "phone_request"
	Verification      Kind = "verification"
	AnswerInApp       Kind = "answer_in_app"
	Story             Kind = "story"
	StoryMention      Kind = "story_mention"
	GroupStoryMention Kind = "group_story_mention"
	StoryReaction     Kind = "story_reaction"
	StoryExpired      Kind = "story_expired"
	AIReply           Kind = "ai_reply"
	AutoReply         Kind = "auto_reply"
	LoginCode         Kind = "login_code"
	ViewOnce          Kind = "view_once"
	ViewOnceVoice     Kind = "view_once_voice"
	MediaFailed       Kind = "media_failed"
	Unreadable        Kind = "unreadable"
	Unknown           Kind = "unknown"
)

var system = map[Kind]bool{Call: true, VideoCall: true, CallMissed: true, VideoCallMissed: true, GroupCall: true, CallStarted: true, VideoCallStarted: true,
	TimerOn: true, TimerOff: true, Screenshot: true, ViewOpened: true, Pinned: true, JoinedApp: true}

// System says that k is a line of the chat itself, not somebody's words (sent as m.notice).
func (k Kind) System() bool { return system[k] }

// The kinds of a Mark. The protocol draws another one as text.
const (
	Bold      = "bold"
	Italic    = "italic"
	Strike    = "strike"
	Underline = "underline"
	Code      = "code"
	Pre       = "pre"
	Quoted    = "quote"
	Hidden    = "hidden"
	Link      = "link"
	Mention   = "mention"
	Button    = "button"  // opens Href; copies the Code inside it; with neither, the chat opens in its own app
	Reply     = "reply"   // sends its words as an answer to this message
	Command   = "command" // sends its words
	Emoji     = "emoji"   // Src is drawn in place of its words, a plain emoji
)

// Mark is one stretch of the message's text. At and Len count UTF-16 units (Units).
type Mark struct {
	At   int    `json:"at"`
	Len  int    `json:"len"`
	Kind string `json:"kind"`
	Href string `json:"href,omitempty"` // Link and Button only: http or https
	Src  string `json:"src,omitempty"`  // Emoji only: mxc
}

// The values of Quote.Of.
const (
	OfMessage = "message"
	OfNote    = "note"
	OfStory   = "story"
	OfForward = "forward"
)

// The values of Quote.How.
const (
	HowMany  = "many"  // passed on many times already
	HowStory = "story" // it is somebody's story
	HowMine  = "mine"  // of OfStory: the account's own story
)

// The values of Content.Call.
const (
	CallVoice = "voice"
	CallVideo = "video"
)

// Picture is a small picture beside a message.
type Picture struct {
	URL    string `json:"url"` // mxc
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// File is a file as it was sent.
type File struct {
	URL      string `json:"url"`
	Name     string `json:"name,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Size     int64  `json:"size,omitempty"`
}

// Count is how many people gave a reaction.
type Count struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

// Post is a channel's post as its network last counted it. A nil number is not known.
type Post struct {
	By        string  `json:"by,omitempty"` // who signed it
	Views     *int64  `json:"views,omitempty"`
	Forwards  *int64  `json:"forwards,omitempty"`
	Reactions []Count `json:"reactions,omitempty"`
}

// Quote is what the message answers or passes on, in the network's own words.
type Quote struct {
	Of   string `json:"of"`
	Name string `json:"name,omitempty"` // who wrote it; of a forward, whom it is from
	Text string `json:"text,omitempty"`

	Picture *Picture `json:"picture,omitempty"`
	How     string   `json:"how,omitempty"` // of a forward or a story
}

// Content is the value of Key.
type Content struct {
	Marks  []Mark    `json:"marks,omitempty"`
	About  *Quote    `json:"about,omitempty"`
	Kind   Kind      `json:"kind,omitempty"`
	At     time.Time `json:"at,omitzero"`      // when an Event or a CallScheduled takes place, or a Giveaway or an AdminInvite ends
	End    time.Time `json:"end,omitzero"`     // when an Event ends; At is its start
	Call   string    `json:"call,omitempty"`   // of a CallScheduled: CallVoice or CallVideo
	Months int       `json:"months,omitempty"` // of a Giveaway or a GiveawayResult: how long the membership is
	Hidden bool      `json:"hidden,omitempty"` // its picture or video is covered until a tap

	Original *File     `json:"original,omitempty"` // the file as sent, when its attachment is a version a browser can draw
	Pictures []Picture `json:"pictures,omitempty"` // a Song's cover, or the small pictures under another card
	Poster   *Picture  `json:"poster,omitempty"`   // the small still that came with a video
	Group    string    `json:"group,omitempty"`    // the same on each part of what was one message on the network
	Timed    bool      `json:"timed,omitempty"`    // it disappears after a time
	Waiting  bool      `json:"waiting,omitempty"`  // our own, not sent yet: the network is not connected
	Post     *Post     `json:"post,omitempty"`
}

// The protocol's limits (limits.ts), in UTF-16 units.
const (
	maxText  = 20_000
	maxMarks = 500
	maxHrefs = 40_000
	maxHref  = 2048
	maxName  = 200
	maxAbout = 300

	maxPictures  = 6
	maxGroup     = 64
	maxReactions = 20
	maxKey       = 256
	maxFileName  = 255
	maxSide      = 100_000
	maxMonths    = 120
)

var (
	hrefRE  = regexp.MustCompile(`^https?://[\x21-\x7e]+$`)
	assetRE = regexp.MustCompile(`^(?:mxc|localmxc)://[\x21-\x2e\x30-\x7e][\x21-\x7e]*$`)
	mimeRE  = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9!#$&^_.+-]{0,126}/[a-z0-9][a-z0-9!#$&^_.+-]{0,126}$`)
)

func isWeb(s string) bool { return len(s) <= maxHref && hrefRE.MatchString(s) }

// isAsset says that the protocol takes s as the address of a file (schema.ts assetUrl).
func isAsset(s string) bool {
	path, err := url.PathUnescape(s)
	return err == nil && len(s) <= maxHref && assetRE.MatchString(s) && !slices.Contains(strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }), "..") && !strings.Contains(path, "\x00")
}

// Units is the length of s as a Mark counts it.
func Units(s string) int { return len(utf16.Encode([]rune(s))) }

// Clean leaves out what would cost more than itself at the protocol: one bad mark there takes all marks, a name that is
// too long is dropped whole.
func (c *Content) Clean() {
	hrefs := 0
	marks := c.Marks[:0:0]
	for _, m := range c.Marks {
		if m.Kind == Button && !isWeb(m.Href) {
			m.Href = ""
		}
		bad := m.At < 0 || m.Len < 1 || m.At+m.Len > maxText || m.Kind == Link && !isWeb(m.Href) || m.Kind == Emoji && !isAsset(m.Src)
		if bad || len(marks) == maxMarks || hrefs+len(m.Href)+len(m.Src) > maxHrefs {
			continue
		}
		hrefs += len(m.Href) + len(m.Src)
		marks = append(marks, m)
	}
	c.Marks = marks
	if c.About != nil {
		q := *c.About
		q.Name = line(q.Name, maxName)
		q.Text = words(q.Text, maxAbout)
		q.Picture = q.Picture.orNone()
		c.About = &q
	}
	c.At, c.End = moment(c.At), moment(c.End)
	if !c.End.After(c.At) {
		c.End = time.Time{}
	}
	if c.Call != CallVoice && c.Call != CallVideo {
		c.Call = ""
	}
	if c.Months < 1 || c.Months > maxMonths {
		c.Months = 0
	}
	c.Poster = c.Poster.orNone()
	if c.Original != nil {
		f := *c.Original
		f.Name, f.Size = line(f.Name, maxFileName), max(f.Size, 0)
		if !mimeRE.MatchString(f.MimeType) {
			f.MimeType = ""
		}
		if c.Original = &f; !isAsset(f.URL) {
			c.Original = nil
		}
	}
	pictures := c.Pictures[:0:0]
	for _, p := range c.Pictures {
		if p, ok := p.clean(); ok && len(pictures) < maxPictures {
			pictures = append(pictures, p)
		}
	}
	c.Pictures = pictures
	if Units(c.Group) > maxGroup {
		c.Group = ""
	}
	if c.Post != nil {
		c.Post = c.Post.clean()
	}
}

func (p Picture) clean() (Picture, bool) {
	if min(p.Width, p.Height) < 1 || max(p.Width, p.Height) > maxSide {
		p.Width, p.Height = 0, 0
	}
	return p, isAsset(p.URL)
}

// orNone is the picture cleaned, nil when there is none the protocol takes.
func (p *Picture) orNone() *Picture {
	if p == nil {
		return nil
	} else if clean, ok := p.clean(); ok {
		return &clean
	}
	return nil
}

// moment is t as the protocol writes a time, zero when it cannot.
func moment(t time.Time) time.Time {
	if t = t.UTC(); t.Year() < 1970 || t.Year() > 9999 {
		return time.Time{}
	}
	return t
}

// clean is nil when nothing is left to say.
func (p Post) clean() *Post {
	p.By = line(p.By, maxName)
	for _, n := range []**int64{&p.Views, &p.Forwards} {
		if *n != nil && **n < 0 {
			*n = nil
		}
	}
	counts := p.Reactions[:0:0]
	for _, r := range p.Reactions {
		if r.Key = line(r.Key, maxKey); r.Key != "" && r.Count > 0 && len(counts) < maxReactions {
			counts = append(counts, r)
		}
	}
	if p.Reactions = counts; p.By == "" && p.Views == nil && p.Forwards == nil && len(counts) == 0 {
		return nil
	}
	return &p
}

// Sanitize is the protocol's sanitizeText: marks count the units of its result, so the two must take out the same.
func Sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))
}

// words is s without outer space, at most max UTF-16 units of it.
func words(s string, max int) string {
	s = strings.TrimSpace(Sanitize(s))
	n := 0
	for i, r := range s {
		if n += utf16.RuneLen(r); n > max {
			return s[:i]
		}
	}
	return s
}

// line is words on one line.
func line(s string, max int) string { return words(strings.Join(strings.Fields(s), " "), max) }

// From is what Say put in a part's Extra.
func From(extra map[string]any) Content {
	c, _ := extra[Key].(Content)
	return c
}

// Say adds c to what part already says: a field that is set in c wins. It is the one writer of Key.
func Say(part *bridgev2.ConvertedMessagePart, c Content) {
	was := From(part.Extra)
	if c.Marks == nil {
		c.Marks = was.Marks
	}
	if c.About == nil {
		c.About = was.About
	}
	if c.Kind == "" {
		c.Kind = was.Kind
	}
	if c.At.IsZero() {
		c.At = was.At
	}
	if c.End.IsZero() {
		c.End = was.End
	}
	c.Call = cmp.Or(c.Call, was.Call)
	c.Months = cmp.Or(c.Months, was.Months)
	c.Poster = cmp.Or(c.Poster, was.Poster)
	c.Hidden = c.Hidden || was.Hidden
	c.Original = cmp.Or(c.Original, was.Original)
	if c.Pictures == nil {
		c.Pictures = was.Pictures
	}
	c.Group = cmp.Or(c.Group, was.Group)
	c.Timed = c.Timed || was.Timed
	c.Waiting = c.Waiting || was.Waiting
	c.Post = cmp.Or(c.Post, was.Post)
	c.Clean()
	if part.Extra == nil {
		part.Extra = map[string]any{}
	}
	part.Extra[Key] = c
}

// Of is a part that is a kind. lines are the network's own words, if any: the page has words for every kind.
func Of(kind Kind, lines ...string) *bridgev2.ConvertedMessagePart {
	part := &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: &event.MessageEventContent{MsgType: event.MsgText, Body: Lines(lines...)},
	}
	if kind.System() {
		part.Content.MsgType = event.MsgNotice
	}
	Say(part, Content{Kind: kind})
	return part
}

// Try is make's part, or a part of kind onFail when make fails, panics or has nothing: one bad part never costs the message.
// The part keeps id either way, so an edit finds it.
func Try(ctx context.Context, id networkid.PartID, onFail Kind, make func(context.Context) (*bridgev2.ConvertedMessagePart, error)) (part *bridgev2.ConvertedMessagePart) {
	defer func() {
		err := recover()
		if err != nil {
			zerolog.Ctx(ctx).Error().Str("panic", fmt.Sprintf("%T", err)).Str("kind", string(onFail)).Msg("Converting a message part panicked")
			part = nil
		}
		if part == nil {
			part = Of(onFail, "")
		}
		part.ID = id
	}()
	part, err := make(ctx)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Str("kind", string(onFail)).Msg("Converting a message part failed")
		return nil
	}
	return part
}

// Complete gives a message that was converted to nothing one part that says so.
func Complete(cm *bridgev2.ConvertedMessage) *bridgev2.ConvertedMessage {
	if len(cm.Parts) == 0 {
		cm.Parts = []*bridgev2.ConvertedMessagePart{Of(Unknown, "")}
	}
	return cm
}

// About says what the message answers or passes on, on its first part. After MergeCaption, which keeps one part's extra only.
func About(cm *bridgev2.ConvertedMessage, q Quote) {
	if len(cm.Parts) > 0 {
		Say(cm.Parts[0], Content{About: &q})
	}
}
