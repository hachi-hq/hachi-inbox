package connector

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
)

// Hachi patches: what the page is told about a message (msgpart), and what LinkedIn says about a chat's unread and missed
// messages.

func participantName(p linkedingo.MessagingParticipant) string {
	switch t := p.ParticipantType; {
	case t.Member != nil:
		return strings.TrimSpace(t.Member.FirstName.Text + " " + t.Member.LastName.Text)
	case t.Organization != nil:
		return t.Organization.Name.Text
	case t.Custom != nil:
		return t.Custom.Name.Text
	case t.Agent != nil:
		return t.Agent.Name.Text
	}
	return ""
}

// hostPages are the things of LinkedIn's own that a message can share besides a post, by the type in their URN.
var hostPages = map[string]struct {
	kind msgpart.Kind
	page string
}{
	"jobPosting":        {msgpart.Job, "jobs/view/"},
	"profile":           {msgpart.Profile, "in/"},
	"company":           {msgpart.Company, "company/"},
	"professionalEvent": {msgpart.Event, "events/"},
}

// cards are the kinds of the cards that linkedingo has no type for.
var cards = map[string]msgpart.Kind{
	"awayMessage":                   msgpart.AutoReply,
	"conversationAdsMessageContent": msgpart.Ad,
	"messageAdRenderContent":        msgpart.Ad,
	"videoMeeting":                  msgpart.CallScheduled,
}

// addCard writes what a card says, or the address of what it shares, into the message's text, and gives what the card is and
// its picture.
func (l *LinkedInClient) addCard(ctx context.Context, content *event.MessageEventContent, rc linkedingo.RenderContent) (msgpart.Content, *linkedingo.VectorImage) {
	if rc.HostURNData != nil {
		urn := rc.HostURNData.HostURN
		host, ok := hostPages[strings.TrimPrefix(strings.TrimPrefix(urn.NthPrefixPart(2), "fsd_"), "fs_")]
		if !ok || urn.IsEmpty() {
			return msgpart.Content{Kind: msgpart.Unknown}, nil
		}
		url := "https://www.linkedin.com/" + host.page + urn.ID()
		msgpart.AddLine(content, url, url)
		if host.page == "in/" {
			l.addKnownPerson(ctx, content, url, networkid.UserID(urn.ID()))
		}
		return msgpart.Content{Kind: host.kind}, nil
	}
	logShape(ctx, rc)
	kind, ok := cards[rc.Other]
	if !ok {
		return msgpart.Content{Kind: msgpart.Unknown}, nil
	}
	c := readCard(rc.OtherRaw)
	c.addTo(content)
	if kind != msgpart.CallScheduled {
		return msgpart.Content{Kind: kind}, c.picture
	} else if c.meetsNow(time.Now()) {
		return msgpart.Content{Kind: msgpart.VideoCallStarted}, nil
	}
	return msgpart.Content{Kind: kind, At: c.at}, nil
}

// addKnownPerson puts the name and picture of a person this account already knows beside the address of their page.
func (l *LinkedInClient) addKnownPerson(ctx context.Context, content *event.MessageEventContent, url string, id networkid.UserID) {
	ghost, err := l.main.Bridge.GetExistingGhostByID(ctx, id)
	if err != nil || ghost == nil || ghost.Name == "" {
		return
	}
	content.BeeperLinkPreviews = append(content.BeeperLinkPreviews, &event.BeeperLinkPreview{
		LinkPreview: event.LinkPreview{CanonicalURL: url, Title: ghost.Name, ImageURL: ghost.AvatarMXC},
		MatchedURL:  url,
	})
}

// maxCatchupPages ends a catch-up that LinkedIn never ends.
const maxCatchupPages = 50

type messagePage = linkedingo.CollectionResponse[linkedingo.MessageMetadata, linkedingo.Message]

// untilAnchor adds the pages before messages, back to the last message the chat has (a catch-up after an absence): one page
// alone would leave a hole in the middle of the chat. The result is oldest first.
func untilAnchor(ctx context.Context, messages []linkedingo.Message, params bridgev2.FetchMessagesParams, cursor string, before func(cursor string) (*messagePage, error)) ([]linkedingo.Message, error) {
	byTime := func(a, b linkedingo.Message) int { return a.DeliveredAt.Compare(b.DeliveredAt.Time) }
	if params.Forward && params.AnchorMessage != nil {
		for page := 1; cursor != "" && slices.MinFunc(messages, byTime).DeliveredAt.After(params.AnchorMessage.Timestamp); page++ {
			if page == maxCatchupPages {
				zerolog.Ctx(ctx).Warn().Int("messages", len(messages)).Msg("Catch-up stopped before the last known message")
				break
			}
			older, err := before(cursor)
			if err != nil {
				return nil, err
			} else if len(older.Elements) == 0 || older.Metadata.PrevCursor == cursor {
				break
			}
			messages, cursor = append(older.Elements, messages...), older.Metadata.PrevCursor
		}
	}
	slices.SortStableFunc(messages, byTime)
	return messages, nil
}

// UnreadHistory is how many of a chat's messages LinkedIn counts as unread. marked: the owner marked the chat unread.
func (l *LinkedInClient) UnreadHistory(portalID networkid.PortalID) (count int, marked, ok bool) {
	l.conversationStateLock.Lock()
	defer l.conversationStateLock.Unlock()
	state, ok := l.conversationReadState[linkedingo.NewURN(portalID)]
	if ok && state.Read {
		return 0, false, true
	} else if !ok || state.UnreadCount == nil {
		return 0, false, false
	}
	return *state.UnreadCount, *state.UnreadCount == 0, true
}
