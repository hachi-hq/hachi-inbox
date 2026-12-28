package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"go.mau.fi/util/variationselector"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/send"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/views"
)

// Participants shown per chat: lists cut them like Beeper (20 in lists, 100 in one chat).
const (
	listParticipants = 20
	chatParticipants = 100
	messagesPage     = 20
)

func (a *API) room(ctx context.Context, chatID string) (*store.Room, error) {
	r, err := a.Store.GetRoom(ctx, chatID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && r.IsSpace) {
		return nil, notFound("Chat")
	}
	return r, err
}

func (a *API) chatPage(w http.ResponseWriter, r *http.Request, search bool) error {
	q := store.RoomQuery{AccountIDs: qList(r, "accountIDs")}
	var err error
	def := 25
	if search {
		def = 50
	}
	if q.Limit, err = qInt(r, "limit", def, 1, 200); err != nil {
		return err
	}
	if q.After, err = qAfter(r); err != nil {
		return err
	}
	cur, err := decCursor(r, "c")
	if err != nil {
		return err
	}
	if q.Cursor, err = cursorTime(cur); err != nil {
		return err
	}
	// pinnedOnly (ours: Beeper's API has no such filter) lists only the chats the owner pinned, with the
	// other filters and paged as ever: pins are few, so the connector's list of a list's pins is one
	// complete answer instead of a scan of every chat for them (which, past its budget, never found an
	// old pin). An older hachi-bridged ignores it, as it does any parameter it does not know: the
	// connector then filters its scan as before.
	pinned, err := qBool(r, "pinnedOnly")
	if err != nil {
		return err
	}
	q.PinnedOnly = pinned != nil && *pinned
	// inbox and unreadOnly are Beeper's on /v1/chats/search only; hachi-bridged takes them on /v1/chats too (task #508),
	// whose chats carry their preview (search's do not): the connector's unread summary asks for
	// inbox=primary&unreadOnly=true and gets the main inbox's unread chats alone, paged, instead of reading every chat
	// for them (which, past its scan's pages or time, left out the older ones). Each means here what it means on search,
	// and what the chats show: unreadOnly is unreadCount > 0 or isMarkedUnread, primary is neither isArchived nor
	// isLowPriority. An older hachi-bridged ignores both on /v1/chats: the connector filters its scan as before.
	if q.Inbox, err = qEnum(r, "inbox", "primary", "low-priority", "archive"); err != nil {
		return err
	}
	unread, err := qBool(r, "unreadOnly")
	if err != nil {
		return err
	}
	q.UnreadOnly = unread != nil && *unread
	if search {
		typ, err := qEnum(r, "type", "single", "group", "any")
		if err != nil {
			return err
		}
		if typ != "any" {
			q.Type = typ
		}
		if q.Scope, err = qEnum(r, "scope", "titles", "participants"); err != nil {
			return err
		}
		muted, err := qBool(r, "includeMuted")
		if err != nil {
			return err
		}
		q.ExcludeMuted = muted != nil && !*muted
		if q.ActivityBefore, err = qDate(r, "lastActivityBefore"); err != nil {
			return err
		}
		if q.ActivityAfter, err = qDate(r, "lastActivityAfter"); err != nil {
			return err
		}
		if raw, ok := r.URL.Query()["query"]; ok && len(raw) > 0 && raw[0] == "" {
			return bad("query must not be empty")
		}
		q.Query = r.URL.Query().Get("query")
	}
	rooms, hasMore, err := a.Store.ListRooms(r.Context(), q)
	if err != nil {
		return err
	}
	items := make([]*views.Chat, 0, len(rooms))
	for _, room := range rooms {
		c, err := a.Views.Chat(r.Context(), room, listParticipants, !search)
		if err != nil {
			return err
		}
		items = append(items, c)
	}
	out := map[string]any{"items": items, "hasMore": hasMore, "oldestCursor": nil, "newestCursor": nil}
	if len(rooms) > 0 {
		first, last := rooms[0], rooms[len(rooms)-1]
		out["newestCursor"] = encCursor(map[string]any{"k": "c", "t": first.LastActivityMS, "id": first.ID})
		out["oldestCursor"] = encCursor(map[string]any{"k": "c", "t": last.LastActivityMS, "id": last.ID})
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (a *API) listChats(w http.ResponseWriter, r *http.Request) error { return a.chatPage(w, r, false) }
func (a *API) searchChats(w http.ResponseWriter, r *http.Request) error {
	return a.chatPage(w, r, true)
}

func (a *API) getChat(w http.ResponseWriter, r *http.Request) error {
	room, err := a.room(r.Context(), r.PathValue("chatID"))
	if err != nil {
		return err
	}
	max, err := qInt(r, "maxParticipantCount", chatParticipants, -1, 500)
	if err != nil {
		return err
	}
	c, err := a.Views.Chat(r.Context(), room, max, false)
	if err != nil {
		return err
	}
	if c.Facts == nil {
		c.Facts = &views.Facts{}
	}
	a.Sender.Facts(r.Context(), room, c.Facts)
	writeJSON(w, http.StatusOK, c)
	return nil
}

func (a *API) listMessages(w http.ResponseWriter, r *http.Request) error {
	room, err := a.room(r.Context(), r.PathValue("chatID"))
	if err != nil {
		return err
	}
	after, err := qAfter(r)
	if err != nil {
		return err
	}
	limit, err := qInt(r, "limit", messagesPage, 1, 100)
	if err != nil {
		return err
	}
	cur, err := decCursor(r, "m")
	if err != nil {
		return err
	}
	var key *int64
	if cur != nil {
		s, ok := cur["s"].(string)
		n, perr := strconv.ParseInt(s, 10, 64)
		if !ok || perr != nil {
			return bad("Invalid cursor")
		}
		key = &n
	}
	// stored=true: what is here, without a wait for the network's older messages.
	bridge := a.Bridge(room.BridgeID)
	if r.URL.Query().Get("stored") == "true" {
		bridge = nil
	}
	evts, hasMore, err := bridges.Page(r.Context(), a.Store, bridge, room, key, after, limit)
	if err != nil {
		return err
	}
	msgs, err := a.Views.Messages(r.Context(), room, evts)
	if err != nil {
		return err
	}
	// Newest first, as Beeper (and fake-beeper's default) answer.
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	out := map[string]any{"items": msgs, "hasMore": hasMore, "oldestCursor": nil, "newestCursor": nil}
	if len(evts) > 0 {
		out["oldestCursor"] = encCursor(map[string]any{"k": "m", "s": ids.FormatSortKey(evts[0].SortKey)})
		out["newestCursor"] = encCursor(map[string]any{"k": "m", "s": ids.FormatSortKey(evts[len(evts)-1].SortKey)})
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (a *API) message(ctx context.Context, room *store.Room, messageID string) (*store.Event, error) {
	e, err := a.Store.GetEvent(ctx, messageID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && e.RoomID != room.ID) {
		return nil, notFound("Message")
	}
	return e, err
}

func (a *API) getMessage(w http.ResponseWriter, r *http.Request) error {
	room, err := a.room(r.Context(), r.PathValue("chatID"))
	if err != nil {
		return err
	}
	e, err := a.message(r.Context(), room, r.PathValue("messageID"))
	if err != nil {
		return err
	}
	msgs, err := a.Views.Messages(r.Context(), room, []*store.Event{e})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, msgs[0])
	return nil
}

// roomBridge is the bridge a room's messages go out through, and whether its login is usable.
func (a *API) roomBridge(room *store.Room) (*bridges.Bridge, error) {
	b := a.Bridge(room.BridgeID)
	if b == nil || b.Login(room.Receiver) == nil {
		return nil, &HTTPError{http.StatusConflict, "ACCOUNT_UNAVAILABLE", "The account of this chat is not connected"}
	}
	return b, nil
}

// reachable says whether something may go to a chat's network: its account is there and not paused.
func (a *API) reachable(ctx context.Context, room *store.Room) error {
	if err := a.roomPaused(ctx, room); err != nil {
		return err
	}
	_, err := a.roomBridge(room)
	return err
}

// writable says whether a message may.
func (a *API) writable(ctx context.Context, room *store.Room) error {
	if room.ReadOnly {
		return &HTTPError{http.StatusForbidden, "FORBIDDEN", "Cannot send messages in this chat"}
	}
	return a.reachable(ctx, room)
}

func (a *API) sendMessage(w http.ResponseWriter, r *http.Request) error {
	room, err := a.room(r.Context(), r.PathValue("chatID"))
	if err != nil {
		return err
	}
	var body struct {
		Text       *string `json:"text"`
		ReplyTo    *string `json:"replyToMessageID"`
		Attachment *struct {
			UploadID string `json:"uploadID"`
			FileName string `json:"fileName"`
			MimeType string `json:"mimeType"`
		} `json:"attachment"`
	}
	if err = readJSON(r, &body, "text", "replyToMessageID", "attachment"); err != nil {
		return err
	}
	req := send.Request{IdemKey: r.Header.Get("Idempotency-Key")}
	if body.Text != nil {
		req.Text = *body.Text
	}
	if body.Attachment != nil {
		if body.Attachment.UploadID == "" {
			return bad("attachment.uploadID is required")
		}
		up, err := a.Store.GetUpload(r.Context(), body.Attachment.UploadID)
		if errors.Is(err, store.ErrNotFound) {
			return notFound("Upload")
		} else if err != nil {
			return err
		}
		req.Upload, req.FileName, req.MimeType = up, body.Attachment.FileName, body.Attachment.MimeType
	}
	if req.Text == "" && req.Upload == nil {
		return bad("text or attachment is required")
	}
	if body.ReplyTo != nil {
		if _, err = a.message(r.Context(), room, *body.ReplyTo); err != nil {
			return err
		}
		req.ReplyTo = *body.ReplyTo
	}
	if b := a.Bridge(room.BridgeID); b != nil && b.Net.NoReplies && req.ReplyTo != "" {
		return notSupported(b.Net.DisplayName + " does not let Hachi answer one message. Send it without the quote.")
	}
	pendingID, err := a.Sender.Send(r.Context(), room, req, func() error { return a.writable(r.Context(), room) })
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"chatID": room.ID, "pendingMessageID": pendingID})
	return nil
}

// retryMessage sends a message that failed once more: the same message, because a person asked.
func (a *API) retryMessage(w http.ResponseWriter, r *http.Request) error {
	room, err := a.room(r.Context(), r.PathValue("chatID"))
	if err != nil {
		return err
	}
	e, err := a.message(r.Context(), room, r.PathValue("messageID"))
	if err != nil {
		return err
	}
	if err = a.Sender.Retry(r.Context(), room, e.ID, r.Header.Get("Idempotency-Key"), func() error { return a.writable(r.Context(), room) }); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"chatID": room.ID, "pendingMessageID": e.ID})
	return nil
}

func (a *API) addReaction(w http.ResponseWriter, r *http.Request) error {
	room, err := a.room(r.Context(), r.PathValue("chatID"))
	if err != nil {
		return err
	}
	target, err := a.message(r.Context(), room, r.PathValue("messageID"))
	if err != nil {
		return err
	}
	var body struct {
		Key  string  `json:"reactionKey"`
		TxID *string `json:"transactionID"`
	}
	if err = readJSON(r, &body, "reactionKey", "transactionID"); err != nil {
		return err
	}
	if body.Key == "" {
		return bad("reactionKey is required")
	}
	txID := ids.Random("txn_")
	if body.TxID != nil {
		txID = *body.TxID
	}
	if done, err := a.reactAtOnce(r.Context(), room, target, body.Key, true); err != nil {
		return err
	} else if done {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "chatID": room.ID, "messageID": target.ID, "reactionKey": body.Key, "transactionID": txID})
		return nil
	}
	if _, err = a.Store.FindReaction(r.Context(), target.ID, string(localmatrix.Me), body.Key); errors.Is(err, store.ErrNotFound) {
		rx := store.Reaction{EventID: ids.Random("$"), RoomID: room.ID, TargetID: target.ID, Sender: string(localmatrix.Me), Key: body.Key, TSMS: time.Now().UnixMilli()}
		content := &event.ReactionEventContent{RelatesTo: event.RelatesTo{Type: event.RelAnnotation, EventID: id.EventID(target.ID), Key: body.Key}}
		if err = a.ask(r.Context(), room, rx.EventID, event.EventReaction, content, func(ctx context.Context) error { return a.Store.AddReaction(ctx, rx) }); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "chatID": room.ID, "messageID": target.ID, "reactionKey": body.Key, "transactionID": txID})
	return nil
}

func (a *API) removeReaction(w http.ResponseWriter, r *http.Request) error {
	room, err := a.room(r.Context(), r.PathValue("chatID"))
	if err != nil {
		return err
	}
	target, err := a.message(r.Context(), room, r.PathValue("messageID"))
	if err != nil {
		return err
	}
	key := r.PathValue("reactionKey")
	rx, err := a.Store.FindReaction(r.Context(), target.ID, string(localmatrix.Me), key)
	if errors.Is(err, store.ErrNotFound) {
		// One kept before 2026-12-23 may have a variation selector: 👍 and 👍️ are the same reaction.
		rx, err = a.Store.FindReaction(r.Context(), target.ID, string(localmatrix.Me), variationselector.Add(key))
	}
	if errors.Is(err, store.ErrNotFound) {
		return notFound("Reaction")
	} else if err != nil {
		return err
	}
	if done, err := a.reactAtOnce(r.Context(), room, target, key, false); err != nil {
		return err
	} else if done {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "chatID": room.ID, "messageID": target.ID, "reactionKey": key})
		return nil
	}
	remove := func(ctx context.Context) error {
		_, err := a.Store.RemoveReaction(ctx, rx.EventID)
		return err
	}
	err = a.ask(r.Context(), room, ids.Random("$"), event.EventRedaction, &event.RedactionEventContent{Redacts: id.EventID(rx.EventID)}, remove)
	if errors.Is(err, bridgev2.ErrTargetMessageNotFound) {
		err = remove(r.Context()) // the network has no such reaction: an older image showed one that it refused
	}
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "chatID": room.ID, "messageID": target.ID, "reactionKey": key})
	return nil
}

// ask hands an event from Me to the network, as a Matrix client would send it, and saves what it did once the network
// took it.
func (a *API) ask(ctx context.Context, room *store.Room, evtID string, evtType event.Type, content any, save func(ctx context.Context) error) error {
	if err := a.reachable(ctx, room); err != nil {
		return err
	}
	raw, _ := json.Marshal(content)
	evt := &event.Event{ID: id.EventID(evtID), RoomID: id.RoomID(room.ID), Sender: localmatrix.Me, Type: evtType, Timestamp: time.Now().UnixMilli(),
		Content: event.Content{Parsed: content, VeryRaw: raw}}
	if rc, ok := content.(*event.RedactionEventContent); ok {
		evt.Redacts = rc.Redacts
	}
	return a.Sender.Ask(ctx, room, evt, func() {
		if err := save(context.Background()); err != nil {
			a.Log.Err(err).Str("chat_id", room.ID).Msg("Failed to save a reaction the network took")
		}
	})
}

func (a *API) markRead(w http.ResponseWriter, r *http.Request) error {
	room, err := a.room(r.Context(), r.PathValue("chatID"))
	if err != nil {
		return err
	}
	if err = a.roomPaused(r.Context(), room); err != nil {
		return err
	}
	var body struct {
		MessageID *string `json:"messageID"`
	}
	if err = readJSON(r, &body, "messageID"); err != nil {
		return err
	}
	var target *store.Event
	if body.MessageID != nil {
		if target, err = a.message(r.Context(), room, *body.MessageID); err != nil {
			return err
		}
	} else if target, err = a.Store.LastEvent(r.Context(), room.ID); err != nil {
		return err
	}
	if target != nil {
		if err = a.Store.MarkRead(r.Context(), room.ID, target.SortKey, true); err != nil {
			return err
		}
		// The receipt goes to the network for the newest message from someone else up to there.
		receiptFor := target
		if target.IsSender {
			if other, _ := a.Store.LastEventFrom(r.Context(), room.ID, true); other != nil && other.SortKey <= target.SortKey {
				receiptFor = other
			}
		}
		if b, err := a.roomBridge(room); err == nil {
			content := &event.ReceiptEventContent{id.EventID(receiptFor.ID): {event.ReceiptTypeRead: {localmatrix.Me: {Timestamp: time.Now()}}}}
			evt := &event.Event{RoomID: id.RoomID(room.ID), Sender: localmatrix.Me, Type: event.EphemeralEventReceipt, Content: event.Content{Parsed: content}}
			// bridgev2 routes receipts by where the event came from (a /sync ephemeral section).
			evt.Mautrix.EventSource = event.SourceEphemeral
			a.Sender.Queue(b, evt)
		}
	} else if err = a.Store.SetInbox(r.Context(), room.ID, "marked_unread", false, true); err != nil {
		return err
	}
	return a.writeChat(w, r, room.ID)
}

func (a *API) writeChat(w http.ResponseWriter, r *http.Request, chatID string) error {
	room, err := a.room(r.Context(), chatID)
	if err != nil {
		return err
	}
	c, err := a.Views.Chat(r.Context(), room, chatParticipants, false)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, c)
	return nil
}

// markUnread is local only: the network is not told (Beeper's mark-unread on WhatsApp archived
// the chat as a side effect; HACHI does not want that). Only iMessage's is (bridges.Actor): it has no such effect there.
func (a *API) markUnread(w http.ResponseWriter, r *http.Request) error {
	room, err := a.room(r.Context(), r.PathValue("chatID"))
	if err != nil {
		return err
	}
	var body struct {
		MessageID *string `json:"messageID"`
	}
	if err = readJSON(r, &body, "messageID"); err != nil {
		return err
	}
	if err = a.Store.SetInbox(r.Context(), room.ID, "marked_unread", true, true); err != nil {
		return err
	}
	if b, err := a.roomBridge(room); err == nil {
		if n, ok := b.Connector.(bridges.Actor); ok {
			if portal, err := b.BR.GetPortalByMXID(r.Context(), id.RoomID(room.ID)); err == nil && portal != nil {
				n.MarkUnread(r.Context(), b.Login(room.Receiver), portal.ID)
			}
		}
	}
	return a.writeChat(w, r, room.ID)
}

// archive is local only and answers with a chat.upserted event at once.
func (a *API) archive(w http.ResponseWriter, r *http.Request) error {
	room, err := a.room(r.Context(), r.PathValue("chatID"))
	if err != nil {
		return err
	}
	var body struct {
		Archived *bool `json:"archived"`
	}
	if err = readJSON(r, &body, "archived"); err != nil {
		return err
	}
	archived := body.Archived == nil || *body.Archived
	if err = a.Store.SetInbox(r.Context(), room.ID, "archived", archived, true); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// pin is the owner pinning a chat to the top of their lists ({"pinned": true}) or unpinning it
// ({"pinned": false}): hachi-bridged's own route (Beeper's API has none). Like archive it is local
// only (the network is not told: its own pin, a favourite tag, still sets the same flag when the
// bridge reports one) and answers with a chat.upserted event at once, so the connector's inbox.db and
// the pages' replicas follow. pinned is required: a missing one is no way of saying which.
func (a *API) pin(w http.ResponseWriter, r *http.Request) error {
	room, err := a.room(r.Context(), r.PathValue("chatID"))
	if err != nil {
		return err
	}
	var body struct {
		Pinned *bool `json:"pinned"`
	}
	if err = readJSON(r, &body, "pinned"); err != nil {
		return err
	}
	if body.Pinned == nil {
		return bad("pinned is required")
	}
	if err = a.Store.SetInbox(r.Context(), room.ID, "pinned", *body.Pinned, true); err != nil {
		return err
	}
	return a.writeChat(w, r, room.ID)
}

func (a *API) searchMessages(w http.ResponseWriter, r *http.Request) error {
	q := store.SearchQuery{Query: r.URL.Query().Get("query"), RoomIDs: qList(r, "chatIDs"), AccountIDs: qList(r, "accountIDs"),
		Sender: r.URL.Query().Get("sender"), MediaTypes: qList(r, "mediaTypes")}
	var err error
	if q.Limit, err = qInt(r, "limit", 20, 1, 20); err != nil {
		return err
	}
	if q.After, err = qAfter(r); err != nil {
		return err
	}
	cur, err := decCursor(r, "s")
	if err != nil {
		return err
	}
	if q.Cursor, err = cursorTime(cur); err != nil {
		return err
	}
	if q.ChatType, err = qEnum(r, "chatType", "group", "single"); err != nil {
		return err
	}
	if q.DateAfter, err = qDate(r, "dateAfter"); err != nil {
		return err
	}
	if q.DateBefore, err = qDate(r, "dateBefore"); err != nil {
		return err
	}
	lowPrio, err := qBool(r, "excludeLowPriority")
	if err != nil {
		return err
	}
	q.ExcludeLowPriority = lowPrio == nil || *lowPrio
	muted, err := qBool(r, "includeMuted")
	if err != nil {
		return err
	}
	q.ExcludeMuted = muted != nil && !*muted
	for _, t := range q.MediaTypes {
		if !contains([]string{"any", "video", "image", "link", "file"}, t) {
			return bad("invalid mediaTypes")
		}
	}
	if q.Sender != "" && q.Sender != "me" && q.Sender != "others" {
		// The sender may be the owner's own ID as the API shows it.
		for _, b := range a.Bridges {
			for _, ul := range b.Logins(r.Context()) {
				if selfOf(b, ul).ID == q.Sender {
					q.Sender = "me"
				}
			}
		}
	}
	evts, hasMore, err := a.Store.SearchEvents(r.Context(), q)
	if err != nil {
		return err
	}
	items := make([]views.Message, 0, len(evts))
	chats := map[string]*views.Chat{}
	rooms := map[string]*store.Room{}
	for _, e := range evts {
		room := rooms[e.RoomID]
		if room == nil {
			if room, err = a.Store.GetRoom(r.Context(), e.RoomID); err != nil {
				return err
			}
			rooms[e.RoomID] = room
			if chats[e.RoomID], err = a.Views.Chat(r.Context(), room, listParticipants, false); err != nil {
				return err
			}
		}
		msgs, err := a.Views.Messages(r.Context(), room, []*store.Event{e})
		if err != nil {
			return err
		}
		items = append(items, msgs[0])
	}
	out := map[string]any{"items": items, "chats": chats, "hasMore": hasMore, "oldestCursor": nil, "newestCursor": nil}
	if len(evts) > 0 {
		first, last := evts[0], evts[len(evts)-1]
		out["newestCursor"] = encCursor(map[string]any{"k": "s", "t": first.TSMS, "id": store.SearchKey(first)})
		out["oldestCursor"] = encCursor(map[string]any{"k": "s", "t": last.TSMS, "id": store.SearchKey(last)})
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}
