package msgconv

// Hachi tests (bridged/third_party/README.md, task #602): what Messenger sent, plain or encrypted, is what the page is
// told, without a word of ours, and one bad part costs only itself.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/proto/armadilloutil"
	"go.mau.fi/whatsmeow/proto/waArmadilloApplication"
	"go.mau.fi/whatsmeow/proto/waArmadilloXMA"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waConsumerApplication"
	"go.mau.fi/whatsmeow/proto/waMediaTransport"
	"go.mau.fi/whatsmeow/proto/waMsgApplication"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/msgpart"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

// media gives an address to any file: the message and the part it is kept under.
type media struct{ bridgev2.MatrixConnector }

func (media) GenerateContentURI(_ context.Context, mediaID networkid.MediaID) (id.ContentURIString, error) {
	info, err := metaid.ParseMediaID(mediaID)
	if err != nil {
		return "", err
	}
	return id.ContentURIString(fmt.Sprintf("mxc:#%s", info.PartID)), nil
}

const uploaded = "mxc://ours/preview.jpg"

// keeper keeps the pictures that come inside a message.
type keeper struct{ bridgev2.MatrixAPI }

func (keeper) UploadMedia(_ context.Context, roomID id.RoomID, data []byte, _, _ string) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	if len(data) == 0 || roomID == "" { // a picture of no chat stays for ever
		return "", nil, fmt.Errorf("nothing to keep")
	}
	return uploaded, nil, nil
}

func hachiConverter() (*MessageConverter, *bridgev2.Portal, *bridgev2.UserLogin) {
	br := &bridgev2.Bridge{Matrix: media{}}
	portal := &bridgev2.Portal{Portal: &database.Portal{MXID: "!chat:ours", RoomType: database.RoomTypeDM, Metadata: &metaid.PortalMetadata{}}, Bridge: br}
	return &MessageConverter{Bridge: br, DirectMedia: true, DisableViewOnce: true}, portal, &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1"}}
}

// said is one line per part: type, kind, about, text, file, card.
func said(t *testing.T, cm *bridgev2.ConvertedMessage) string {
	t.Helper()
	var out []string
	for _, part := range cm.Parts {
		c := msgpart.From(part.Extra)
		line := strings.TrimPrefix(string(part.Content.MsgType), "m.") + "/" + string(c.Kind)
		if c.About != nil {
			line += fmt.Sprintf(" [%s: %s]", c.About.Of, c.About.Text)
		}
		line += " " + part.Content.Body
		pictures := []id.ContentURIString{part.Content.URL}
		if info := part.Content.Info; info != nil && info.ThumbnailURL != "" {
			line += " map<" + string(info.ThumbnailURL) + ">"
			pictures = append(pictures, info.ThumbnailURL)
		}
		if strings.Contains(part.Content.FormattedBody, `data-hachi="button"`) {
			line += " BUTTON"
		}
		if part.Content.URL != "" {
			line += " <" + string(part.Content.URL) + ">"
		}
		for _, p := range part.Content.BeeperLinkPreviews {
			line += fmt.Sprintf(" {%s; %s; %s; %s}", p.CanonicalURL, p.Title, p.Description, p.ImageURL)
			pictures = append(pictures, p.ImageURL)
		}
		for _, p := range pictures {
			// The picture is asked for by its part: that part must know where it is.
			if p == uploaded {
				continue // it is a file of ours
			}
			if meta, _ := part.DBMetadata.(*metaid.MessageMetadata); p != "" && (string(p) != "mxc:#"+string(part.ID) || meta == nil || meta.DirectMediaMeta == nil) {
				line += fmt.Sprintf(" LOST(%s in part %q)", p, part.ID)
			}
		}
		if part.DontBridge {
			line += " HIDDEN"
		}
		out = append(out, strings.ReplaceAll(line, "\n", "/"))
	}
	return strings.Join(out, " | ")
}

func TestHachiEveryPlainMessengerMessageIsShown(t *testing.T) {
	pic := func(name string) string {
		return `"PreviewUrl":"https://cdn.example/` + name + `.jpg","PreviewUrlMimeType":"image/jpeg"`
	}
	xma := func(fields, cta string) string {
		return `"XMAAttachments":[{` + fields + `,"CTA":{` + cta + `}}]`
	}
	const page = `"Type_":"xma_web_url","ActionUrl":"https://l.facebook.com/l.php?u=https%3A%2F%2Fx.example%2Fa"`
	const story = `"TargetId":1,"ActionUrl":"https://www.facebook.com/stories/10/"`
	for _, c := range []struct{ name, msg, want string }{
		{"words", `"Text":"hi"`, "text/ hi"},
		{"forwarded", `"Text":"hi","IsForwarded":true`, "text/ [forward: ] hi"},
		{"reply", `"Text":"yes","ReplySourceId":"mid.1","ReplySourceTypeV2":1,"ReplyMessageText":"Lunch?","ReplySnippet":"You replied"`, "text/ [message: Lunch?] yes"},
		{"line of the chat", `"Text":"Ana named the group Climbing.","IsAdminMessage":true`, "notice/ Ana named the group Climbing."},
		{"call", `"Text":"Ana called you.","IsAdminMessage":true`, "notice/ Ana called you."},
		{"call with its type", `"Text":"Ana 给你打了电话。","IsAdminMessage":true,"AdminMsgCtaType":"xma_rtc_missed_audio_call"`, "notice/call_missed "},
		{"event with its type", `"Text":"Ana created Climbing.","IsAdminMessage":true,"AdminMsgCtaType":"xma_fb_event"`, "notice/event Ana created Climbing."},
		{"a type nobody knows", `"Text":"Ana did it.","IsAdminMessage":true,"AdminMsgCtaType":"xma_new"`, "notice/ Ana did it."},
		{"messages go away", `"Text":"Ana turned on disappearing messages.","IsAdminMessage":true`, "notice/timer_on Ana"},
		{"one of three pictures gone", `"BlobAttachments":[{"AttachmentFbid":"1","AttachmentType":2,` + pic("a") + `},{"AttachmentFbid":"2","AttachmentType":2},{"AttachmentFbid":"3","AttachmentType":2,` + pic("b") + `}]`,
			"image/ a.jpg <mxc:#blob_attachment_0> | text/media_failed  | image/ b.jpg <mxc:#blob_attachment_2>"},
		{"picture with words", `"Text":"look","BlobAttachments":[{"AttachmentType":2,` + pic("a") + `}]`, "image/ look <mxc:#blob_attachment_0>"},
		{"view once", `"Attachments":[{"AttachmentType":2,"EphemeralMediaViewMode":1,` + pic("a") + `}]`, "text/view_once "},
		{"link", `"Text":"see https://x.example/a",` + xma(`"AttachmentType":7,"TitleText":"A page","SubtitleText":"x.example",`+pic("a"), page), "text/ see https://x.example/a {https://x.example/a; A page; x.example; mxc:#}"},
		{"link alone", xma(`"AttachmentType":7,"TitleText":"A page"`, page), "text/ https://x.example/a {https://x.example/a; A page; ; }"},
		{"post", xma(`"AttachmentType":7,"TitleText":"To the sea","HeaderTitle":"Ana","CaptionBodyText":"Five hours",`+pic("a"), `"TargetId":5,"ActionUrl":"https://www.facebook.com/p/1"`),
			"text/ https://www.facebook.com/p/1 {https://www.facebook.com/p/1; To the sea; Ana/Five hours; mxc:#xma_attachment_0}"},
		{"post with words", `"Text":"wow",` + xma(`"AttachmentType":7,"TitleText":"To the sea",`+pic("a"), `"TargetId":5,"ActionUrl":"https://www.facebook.com/p/1"`),
			"text/ wow {https://www.facebook.com/p/1; To the sea; ; mxc:#xma_attachment_0}"},
		{"marketplace", xma(`"TitleText":"Red chair","SubtitleText":"$80"`, `"TargetId":5,"ActionUrl":"https://www.facebook.com/marketplace/item/9/"`),
			"text/ https://www.facebook.com/marketplace/item/9/ {https://www.facebook.com/marketplace/item/9/; Red chair; $80; }"},
		{"event", xma(`"TitleText":"Climbing","SubtitleText":"Saturday"`, `"TargetId":5,"ActionUrl":"https://www.facebook.com/events/9/"`),
			"text/ https://www.facebook.com/events/9/ {https://www.facebook.com/events/9/; Climbing; Saturday; }"},
		{"reel with its video", xma(`"AttachmentType":4,"TitleText":"Waves","PlayableUrl":"https://cdn.example/v.mp4","PlayableUrlMimeType":"video/mp4"`, `"TargetId":5,"ActionUrl":"https://www.facebook.com/reel/9"`),
			"video/ https://www.facebook.com/reel/9 <mxc:#xma_attachment_0> {https://www.facebook.com/reel/9; Waves; ; }"},
		{"answer to a story", `"Text":"nice","ReplySourceTypeV2":4,"ReplySnippet":"Replied to your story",` + xma(pic("a"), story), "text/ [story: ] nice {https://www.facebook.com/stories/10/; ; ; mxc:#xma_attachment_0}"},
		{"reaction to a story", `"Text":"😍","ReplySourceTypeV2":5,"ReplySnippet":"Reacted to your story",` + xma(pic("a"), story), "text/story_reaction 😍 {https://www.facebook.com/stories/10/; ; ; mxc:#xma_attachment_0}"},
		{"reaction, account in Chinese", `"Text":"❤️","ReplySourceTypeV2":4,"ReplySnippet":"对你的动态表示"`, "text/story_reaction ❤️"},
		{"two emoji are words", `"Text":"😍😍","ReplySourceTypeV2":4,"ReplySnippet":"回复了你的动态"`, "text/ [story: ] 😍😍"},
		{"story gone", xma(`"AttachmentType":7`, story), "text/story_expired "},
		{"story gone, and said to be a story", `"ReplySourceTypeV2":4,` + xma(`"AttachmentType":7`, story), "text/story_expired "},
		{"story", `"ReplySourceTypeV2":4,` + xma(`"HeaderTitle":"Ana",`+pic("a"), story), "text/story https://www.facebook.com/stories/10/ {https://www.facebook.com/stories/10/; Ana; ; mxc:#xma_attachment_0}"},
		{"answer to a note", `"Text":"me too","ReplySourceTypeV2":10,"ReplyMessageText":"To the sea"`, "text/ [note: To the sea] me too"},
		{"place", xma(`"TitleText":"Pinned","SubtitleText":"East gate"`, `"Type_":"xma_live_location_sharing","NativeUrl":"30.55,114.37"`), "location/ Pinned/East gate"},
		{"place with its map", xma(`"TitleText":"Pinned",`+pic("map"), `"Type_":"xma_live_location_sharing","NativeUrl":"30.55,114.37"`), "location/ Pinned map<mxc:#xma_attachment_0>"},
		{"live place", xma(`"TitleText":"Ana shares","SubtitleText":"59 minutes"`, `"Type_":"xma_live_location_sharing"`), "text/live_location Ana shares/59 minutes"},
		{"buttons", xma(`"TitleText":"Which day?","AttachmentCta1Id":1,"Cta1Title":"Saturday","AttachmentCta2Id":2,"Cta2Title":"Sunday"`, `"CtaId":1`), "text/ Which day?/Saturday/Sunday BUTTON"},
		{"button of the card", xma(`"TitleText":"Cup","AttachmentCta1Id":1,"Cta1Title":"Buy"`, `"CtaId":1,"TargetId":1,"ActionUrl":"https://x.example/cup"`), "text/ https://x.example/cup {https://x.example/cup; Cup; ; }"},
		{"button that leads nowhere", xma(`"TitleText":"Cup","AttachmentCta1Id":1,"Cta1Title":"Buy"`, `"CtaId":2,"ActionUrl":"https://x.example/cup"`), "text/ https://x.example/cup {https://x.example/cup; Cup; ; }"},
		{"poll without its options", xma(`"ListItemsDescriptionText":"Which day?"`, `"Type_":"xma_poll_details_card"`), "text/poll Which day?"},
		{"a card with nothing", `"XMAAttachments":[{"AttachmentFbid":"1"}]`, "text/unknown "},
		{"nothing", `"MessageId":"mid.1"`, "text/unknown "},
	} {
		t.Run(c.name, func(t *testing.T) {
			msg := table.WrappedMessage{LSInsertMessage: &table.LSInsertMessage{}}
			if err := json.Unmarshal([]byte(`{`+c.msg+`}`), &msg); err != nil {
				t.Fatal(err)
			}
			mc, portal, login := hachiConverter()
			cm, err := mc.ToMatrix(context.Background(), portal, nil, login, nil, "fb:1", &msg)
			if err != nil {
				t.Fatal(err)
			}
			if got := said(t, cm); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

func sub(t *testing.T, msg proto.Message, version int32) *waCommon.SubProtocol {
	t.Helper()
	out, err := armadilloutil.Marshal(msg, version)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func imageTransport(path string) *waMediaTransport.ImageTransport {
	return &waMediaTransport.ImageTransport{Integral: &waMediaTransport.ImageTransport_Integral{Transport: &waMediaTransport.WAMediaTransport{
		Integral:  &waMediaTransport.WAMediaTransport_Integral{DirectPath: &path},
		Ancillary: &waMediaTransport.WAMediaTransport_Ancillary{Mimetype: new("image/jpeg")},
	}}}
}

func fromJSON[T proto.Message](t *testing.T, into T, raw string) T {
	t.Helper()
	if err := protojson.Unmarshal([]byte(raw), into); err != nil {
		t.Fatal(err)
	}
	return into
}

func convertEncrypted(t *testing.T, msg armadilloMessage, meta *waMsgApplication.MessageApplication_Metadata) *bridgev2.ConvertedMessage {
	t.Helper()
	mc, portal, login := hachiConverter()
	return mc.WhatsAppToMatrix(context.Background(), portal, nil, nil, login, keeper{}, "wa:1", &events.FBMessage{Message: msg,
		FBApplication: &waMsgApplication.MessageApplication{Metadata: meta}})
}

type armadilloMessage = interface {
	proto.Message
	IsMessageApplicationSub()
}

func TestHachiEveryEncryptedMessengerMessageIsShown(t *testing.T) {
	contact := func(name, vcard string) *waConsumerApplication.ConsumerApplication_ContactMessage {
		return &waConsumerApplication.ConsumerApplication_ContactMessage{Contact: sub(t, &waMediaTransport.ContactTransport{
			Integral:  &waMediaTransport.ContactTransport_Integral{Contact: &waMediaTransport.ContactTransport_Integral_Vcard{Vcard: vcard}},
			Ancillary: &waMediaTransport.ContactTransport_Ancillary{DisplayName: &name},
		}, 1)}
	}
	consumer := func(raw string) armadilloMessage {
		return fromJSON(t, &waConsumerApplication.ConsumerApplication{}, `{"payload":{"content":`+raw+`}}`)
	}
	person := func(content *waConsumerApplication.ConsumerApplication_Content) armadilloMessage {
		return &waConsumerApplication.ConsumerApplication{Payload: &waConsumerApplication.ConsumerApplication_Payload{Payload: &waConsumerApplication.ConsumerApplication_Payload_Content{Content: content}}}
	}
	own := func(content *waArmadilloApplication.Armadillo_Content) armadilloMessage {
		return &waArmadilloApplication.Armadillo{Payload: &waArmadilloApplication.Armadillo_Payload{Payload: &waArmadilloApplication.Armadillo_Payload_Content{Content: content}}}
	}
	arm := func(raw string) armadilloMessage {
		return fromJSON(t, &waArmadilloApplication.Armadillo{}, `{"payload":{"content":`+raw+`}}`)
	}
	card := func(raw string, inner string, pictures ...string) armadilloMessage {
		c := fromJSON(t, &waArmadilloXMA.ExtendedContentMessage{}, `{`+raw+`}`)
		for _, p := range pictures {
			c.Previews = append(c.Previews, sub(t, imageTransport(p), 2))
		}
		if inner != "" {
			c.AssociatedMessage = sub(t, &waMsgApplication.MessageApplication{Payload: &waMsgApplication.MessageApplication_Payload{Content: &waMsgApplication.MessageApplication_Payload_SubProtocol{
				SubProtocol: &waMsgApplication.MessageApplication_SubProtocolPayload{SubProtocol: &waMsgApplication.MessageApplication_SubProtocolPayload_ConsumerMessage{ConsumerMessage: sub(t, consumer(inner), 1)}}}}}, 2)
		}
		return own(&waArmadilloApplication.Armadillo_Content{Content: &waArmadilloApplication.Armadillo_Content_ExtendedContentMessage{ExtendedContentMessage: c}})
	}
	gallery := &waArmadilloApplication.Armadillo_Content_ImageGalleryMessage{}
	for _, p := range []string{"/a", "/b", "/c"} {
		gallery.Images = append(gallery.Images, sub(t, imageTransport(p), 1))
	}
	raw, err := protojson.Marshal(sub(t, &waMediaTransport.DocumentTransport{Integral: &waMediaTransport.DocumentTransport_Integral{Transport: &waMediaTransport.WAMediaTransport{
		Integral:  &waMediaTransport.WAMediaTransport_Integral{DirectPath: new("/s")},
		Ancillary: &waMediaTransport.WAMediaTransport_Ancillary{Mimetype: new("audio/mpeg")},
	}}}, 1))
	if err != nil {
		t.Fatal(err)
	}
	document := `{"fileName":"Blue.mp3","document":` + string(raw) + `}`
	link := func(url string) string { return `"ctas":[{"nativeURL":"` + url + `"}]` }
	for _, c := range []struct {
		name string
		msg  armadilloMessage
		want string
	}{
		{"words", consumer(`{"messageText":{"text":"hi"}}`), "text/ hi"},
		{"three pictures", own(&waArmadilloApplication.Armadillo_Content{Content: &waArmadilloApplication.Armadillo_Content_ImageGalleryMessage_{ImageGalleryMessage: gallery}}),
			"image/ image.jpg <mxc:#> | image/ image.jpg <mxc:#1> | image/ image.jpg <mxc:#2>"},
		{"a picture that cannot be read", consumer(`{"imageMessage":{"caption":{"text":"look"}}}`), "text/media_failed "},
		{"contact", person(&waConsumerApplication.ConsumerApplication_Content{Content: &waConsumerApplication.ConsumerApplication_Content_ContactMessage{ContactMessage: contact("Ana", "BEGIN:VCARD\r\nFN:Ana\r\nTEL;TYPE=CELL:+1 555 0100\r\nitem1.TEL:tel:+15550101\r\nEND:VCARD")}}), "text/contact Ana/+1 555 0100/+15550101"},
		{"contacts", person(&waConsumerApplication.ConsumerApplication_Content{Content: &waConsumerApplication.ConsumerApplication_Content_ContactsArrayMessage{ContactsArrayMessage: &waConsumerApplication.ConsumerApplication_ContactsArrayMessage{
			Contacts: []*waConsumerApplication.ConsumerApplication_ContactMessage{contact("Ana", "TEL:1"), contact("Bo", "")}}}}), "text/contact Ana/1/Bo"},
		{"place", consumer(`{"locationMessage":{"location":{"degreesLatitude":30.5,"degreesLongitude":114.3,"name":"Tea house"},"address":"Lake road 1"}}`), "location/ Tea house/Lake road 1"},
		{"live place", consumer(`{"liveLocationMessage":{"location":{"degreesLatitude":30.5,"degreesLongitude":114.3},"caption":{"text":"nearly there"}}}`), "location/live_location nearly there"},
		{"poll", consumer(`{"pollCreationMessage":{"name":"Which day?","options":[{"optionName":"Saturday"},{"optionName":"Sunday"}]}}`), "text/poll Which day?/- Saturday/- Sunday"},
		{"vote", consumer(`{"pollUpdateMessage":{}}`), ""},
		{"invitation", consumer(`{"groupInviteMessage":{"groupName":"Climbing","caption":{"text":"come along"}}}`), "text/group_invite come along/Climbing"},
		{"invitation with its code", consumer(`{"groupInviteMessage":{"groupName":"Climbing","inviteCode":"Ab/1"}}`), "text/group_invite https://m.me/j/Ab%2F1/ {https://m.me/j/Ab%2F1/; Climbing; ; }"},
		{"invitation with a picture", consumer(`{"groupInviteMessage":{"groupName":"Climbing","inviteCode":"Ab1","JPEGThumbnail":"/9j/","caption":{"text":"come along"}}}`),
			"text/group_invite come along {https://m.me/j/Ab1/; Climbing; ; mxc://ours/preview.jpg}"},
		{"a song as a file", consumer(`{"documentMessage":` + document + `}`), "audio/ Blue.mp3 <mxc:#>"},
		{"link", consumer(`{"extendedTextMessage":{"text":{"text":"see https://x.example/a"},"canonicalURL":"https://x.example/a","title":"A page"}}`), "text/ see https://x.example/a {https://x.example/a; A page; ; }"},
		{"view once", consumer(`{"viewOnceMessage":{"imageMessage":{}}}`), "text/view_once "},
		{"view once, Messenger's", arm(`{"ravenMessageMsgr":{"ephemeralType":"ALLOW_REPLAY"}}`), "text/view_once "},
		{"opened", arm(`{"ravenActionNotifMessage":{"actionType":"PLAYED"}}`), "notice/view_opened "},
		{"screenshot", arm(`{"screenshotAction":{"screenshotType":"SCREENSHOT_IMAGE"}}`), "notice/screenshot "},
		{"thumb", arm(`{"commonSticker":{"stickerType":"SMALL_LIKE"}}`), "text/ 👍"},
		{"payment", arm(`{"paymentsTransactionMessage":{"amount":"50.00","currency":"USD","paymentStatus":"TRANSFER_COMPLETED"}}`), "text/payment_done 50.00 USD"},
		{"payment asked for", arm(`{"paymentsTransactionMessage":{"amount":"50.00","currency":"USD","paymentStatus":"REQUEST_INITED"}}`), "text/payment_request 50.00 USD"},
		{"code", arm(`{"networkVerificationMessage":{"codeText":"123 456"}}`), "text/verification 123 456"},
		{"answer to a note", arm(`{"noteReplyMessage":{"textContent":{"text":"me too"},"noteText":{"text":"To the sea"}}}`), "text/ [note: To the sea] me too"},
		{"something new", arm(`{}`), "text/unknown "},
		{"missed call", card(`"targetType":"RTC_MISSED_AUDIO_CALL","titleText":"Missed voice call","ctas":[{"title":"Call back","nativeURL":"fb-messenger://call"}]`, ""), "notice/call_missed "},
		{"call that ended", card(`"targetType":"RTC_AUDIO_CALL","titleText":"Voice call","subtitleText":"3 mins"`, ""), "notice/call 3 mins"},
		{"call without a length", card(`"targetType":"RTC_VIDEO_CALL","titleText":"Video call","subtitleText":"Tap to call back"`, ""), "notice/video_call "},
		{"group call", card(`"targetType":"RTC_GROUP_VIDEO_CALL","titleText":"Group video call"`, ""), "notice/video_call "},
		{"group call that ended", card(`"targetType":"RTC_GROUP_AUDIO_CALL","titleText":"Group call","subtitleText":"3 mins"`, ""), "notice/group_call 3 mins"},
		{"missed group call", card(`"targetType":"RTC_MISSED_GROUP_AUDIO_CALL","titleText":"Missed group call"`, ""), "notice/call_missed "},
		{"call going on", card(`"targetType":"RTC_ONGOING_VIDEO_CALL","titleText":"Video call"`, ""), "notice/video_call_started "},
		{"shared person", card(`"targetType":"FB_PROFILE_DIRECTORY_ITEM","titleText":"Ana",`+link("fb-messenger://profile/42"), ""), "text/profile https://www.facebook.com/42 {https://www.facebook.com/42; Ana; ; }"},
		{"shared page", card(`"targetType":"MSG_EXTERNAL_LINK_SHARE","titleText":"A page","messageText":"see https://x.example/a",`+link("https://x.example/a"), "", "/a"), "text/ see https://x.example/a {https://x.example/a; A page; ; mxc:#}"},
		{"shared post", card(`"targetType":"FB_FEED_SHARE","titleText":"To the sea","headerTitle":"Ana","subtitleText":"Five hours",`+link("https://www.facebook.com/p/1"), "", "/a"),
			"text/ https://www.facebook.com/p/1 {https://www.facebook.com/p/1; To the sea; Ana/Five hours; mxc:#}"},
		{"memory without a link", card(`"targetType":"MSG_MEMORIES_SHARE","titleText":"Three years ago","ctas":[{"title":"View","nativeURL":"fb-messenger://memories"}]`, "", "/a"), "image/ Three years ago/View BUTTON <mxc:#>"},
		{"money", card(`"targetType":"MSG_P2P_PAYMENT","titleText":"$50.00","subtitleText":"Done"`, ""), "text/payment $50.00/Done"},
		{"place in a card", card(`"targetType":"MSG_LOCATION_SHARING","titleText":"Pinned",`+link("messenger://location_share?lat=30.5&long=114.3"), ""), "location/ Pinned"},
		{"place in a card with its map", card(`"targetType":"MSG_LOCATION_SHARING","titleText":"Pinned",`+link("messenger://location_share?lat=30.5&long=114.3"), "", "/map"), "location/ Pinned map<mxc:#>"},
		{"asked where", card(`"targetType":"MSG_LOCATION_SHARING_V2","titleText":"Ana asks where you are",`+link("fb-messenger://location_request?id=1"), ""), "text/location_request Ana asks where you are"},
		{"answer to a story", card(`"targetType":"FB_STORY_REPLY","titleText":"Replied to your story",`+link("https://www.facebook.com/stories/1/"), `{"messageText":{"text":"nice"}}`, "/a"),
			"text/ [story: ] nice {https://www.facebook.com/stories/1/; Replied to your story; ; mxc:#}"},
		{"reaction to a story", card(`"targetType":"FB_STORY_REPLY","titleText":"对你的动态表示",`+link("https://www.facebook.com/stories/1/"), `{"messageText":{"text":"😍"}}`),
			"text/story_reaction 😍 {https://www.facebook.com/stories/1/; 对你的动态表示; ; }"},
		{"mention in a story", card(`"targetType":"FB_STORY_MENTION","titleText":"Mentioned you",`+link("https://www.facebook.com/stories/1/"), ""), "text/story_mention https://www.facebook.com/stories/1/ {https://www.facebook.com/stories/1/; Mentioned you; ; }"},
		{"a card with nothing", card(`"targetType":"UNSUPPORTED"`, ""), "text/unknown "},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := said(t, convertEncrypted(t, c.msg, nil)); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
	quoted := &waMsgApplication.MessageApplication_Payload{Content: &waMsgApplication.MessageApplication_Payload_SubProtocol{SubProtocol: &waMsgApplication.MessageApplication_SubProtocolPayload{
		SubProtocol: &waMsgApplication.MessageApplication_SubProtocolPayload_ConsumerMessage{ConsumerMessage: sub(t, consumer(`{"messageText":{"text":"Lunch?"}}`), 1)}}}}
	yes := consumer(`{"messageText":{"text":"yes"}}`)
	if got := said(t, convertEncrypted(t, yes, &waMsgApplication.MessageApplication_Metadata{QuotedMessage: &waMsgApplication.MessageApplication_Metadata_QuotedMessage{Payload: quoted}})); got != "text/ [message: Lunch?] yes" {
		t.Errorf("a reply: %s", got)
	}
	if got := said(t, convertEncrypted(t, yes, &waMsgApplication.MessageApplication_Metadata{IsForwarded: new(true)})); got != "text/ [forward: ] yes" {
		t.Errorf("a forward: %s", got)
	}
}

// The types that look like others but are only links have no kind.
func TestHachiWhatACardIs(t *testing.T) {
	for name, want := range map[string]string{
		"FB_STORY_REPLY": "/story", "FB_QUICKSNAP_REACTION_REPLY": "story_reaction/story", "IG_STORY_HIGHLIGHT_REACTION": "story_reaction/story",
		"MSG_NOTE_REPLY": "/note", "IG_STORY_PHOTO_HIGHLIGHT_SHARE": "story/", "FB_STORY_MENTION": "story_mention/", "MSG_AI_CONTACT": "contact/",
		"GEN_AI_RICH_RESPONSE": "ai_reply/", "RTC_MISSED_GROUP_VIDEO_CALL": "video_call_missed/", "RTC_ONGOING_AUDIO_CALL": "call_started/", "RTC_ONGOING_VIDEO_CALL": "video_call_started/",
		"RTC_MISSED_GROUP_AUDIO_CALL": "call_missed/", "RTC_GROUP_AUDIO_CALL": "group_call/", "RTC_GROUP_VIDEO_CALL": "video_call/",
		"MSG_STORYTELLING_PROMPT": "/", "MSG_NOTE_MENTION": "/", "MSG_SHARED_ALBUM_REPLY": "/", "FB_FEED_POST_REACTION_REPLY": "/",
		"MSG_GEN_AI_MEMU_ONBOARDING_RESPONSE": "/", "MSG_HIGHLIGHTS_TAB_LOCAL_EVENT_REPLY": "/",
	} {
		number, ok := waArmadilloXMA.ExtendedContentMessage_ExtendedContentType_value[name]
		kind, about := targetOf(waArmadilloXMA.ExtendedContentMessage_ExtendedContentType(number).String())
		if got := string(kind) + "/" + about; !ok || got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}

// A sound sent as a file keeps its name; what somebody recorded has only a name that Meta made.
func TestHachiASoundWithANameIsAFile(t *testing.T) {
	for name, voice := range map[string]bool{"Blue.mp3": false, "audioclip-1766577600000-4500.mp4": true, "": true} {
		mc, portal, login := hachiConverter()
		cm, err := mc.ToMatrix(context.Background(), portal, nil, login, nil, "fb:1", &table.WrappedMessage{LSInsertMessage: &table.LSInsertMessage{},
			BlobAttachments: []*table.LSInsertBlobAttachment{{AttachmentType: table.AttachmentTypeAudio, Filename: name, PlayableUrl: "https://cdn.example/x.mp4", PlayableUrlMimeType: "audio/mpeg"}}})
		if err != nil {
			t.Fatal(err)
		}
		if c := cm.Parts[0].Content; c.MsgType != "m.audio" || (c.MSC3245Voice != nil) != voice || name != "" && c.Body != name {
			t.Errorf("%q: %+v", name, c)
		}
	}
}

func TestHachiWhatAPaymentIs(t *testing.T) {
	for status, want := range map[string]msgpart.Kind{
		"REQUEST_DECLINED": msgpart.PaymentDeclined, "REQUEST_CANCELED": msgpart.PaymentCancelled, "REQUEST_TRANSFER_COMPLETED": msgpart.PaymentDone,
		"TRANSFER_EXPIRED": msgpart.PaymentFailed, "TRANSFER_PENDING": msgpart.Payment, "TRANSFER_REFUNDED": msgpart.Payment,
	} {
		if got := paymentKind(status); got != want {
			t.Errorf("%s: %s, want %s", status, got, want)
		}
	}
}

// A story whose picture did not load now is not gone: its link stays.
func TestHachiAStoryIsNotGoneForItsPicture(t *testing.T) {
	const link = "https://www.facebook.com/stories/10/"
	for picture, want := range map[string]msgpart.Kind{"": msgpart.StoryExpired, "https://cdn.example/a.jpg": ""} {
		part := xmaCard(&table.WrappedXMA{LSInsertXmaAttachment: &table.LSInsertXmaAttachment{ActionUrl: link, PreviewUrl: picture}}).on(plainWords())
		if got := msgpart.From(part.Extra).Kind; got != want || (want == "" && part.Content.Body != link) {
			t.Errorf("picture %q: %q %q", picture, got, part.Content.Body)
		}
	}
}
