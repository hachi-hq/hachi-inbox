// Package whatsapp is the WhatsApp network: mautrix-whatsapp's bridgev2 connector (whatsmeow).
package whatsapp

import (
	"context"
	"time"

	"go.mau.fi/mautrix-whatsapp/pkg/connector"
	"go.mau.fi/mautrix-whatsapp/pkg/waid"
	"go.mau.fi/util/ptr"
	"go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
)

// Network is WhatsApp as bridge local-whatsapp.
func Network() bridges.Network {
	return bridges.Network{
		Name: "whatsapp", BridgeID: "local-whatsapp", Type: "whatsapp", DisplayName: "WhatsApp", ChatNetwork: "WhatsApp",
		NewConnector: newConnector,
		// History arrives in bursts for a while after linking; portals are made DispatchWait
		// after the last burst.
		// A full sync (a year) comes in payloads minutes apart on a big account.
		FirstSyncQuiet: 90 * time.Second,
		FirstSyncMax:   30 * time.Minute,
		HistoryUnread:  historyUnread,
		// A reconnect scanned with another number adds that number and leaves the old account as it was (2026-12-21).
		KeepOverridden: true,
		ChatKind:       chatKind,
	}
}

func chatKind(p *database.Portal) (string, int) {
	if jid, err := waid.ParsePortalID(p.ID); err == nil && jid.Server == types.NewsletterServer {
		return "channel", 0
	}
	return "", 0
}

// historyUnread is the chat's unread count from the history sync. mautrix-whatsapp marks a
// forward backfill read only when that count is 0, so bridgev2 alone cannot tell 3 unread from 100.
func historyUnread(ctx context.Context, conn bridgev2.NetworkConnector, portal networkid.PortalKey) (int, bool, bool) {
	wa, ok := conn.(*Connector)
	if !ok || wa.DB == nil {
		return 0, false, false
	}
	jid, err := waid.ParsePortalID(portal.ID)
	if err != nil {
		return 0, false, false
	}
	conv, err := wa.DB.Conversation.Get(ctx, networkid.UserLoginID(portal.Receiver), jid)
	if err != nil || conv == nil {
		return 0, false, false
	}
	return int(ptr.Val(conv.UnreadCount)), ptr.Val(conv.MarkedAsUnread), true
}

func newConnector() (bridgev2.NetworkConnector, error) {
	wa := &connector.WhatsAppConnector{}
	if err := bridges.DefaultConfig(wa); err != nil {
		return nil, err
	}
	cfg := &wa.Config
	// The name shown under Linked devices on the phone.
	cfg.OSName = "HACHI"
	cfg.BrowserName = "unknown"
	// People are shown by their own names; the "(WA)" suffix is for Matrix rooms mixing networks.
	cfg.DisplaynameTemplate = `{{or .FullName .BusinessName .PushName .Phone .RedactedPhone}}`
	// Chats archived on the phone start archived here (Beeper's archive is m.lowpriority).
	cfg.ArchiveTag = event.RoomTagLowPriority
	// And the ones pinned there start pinned.
	cfg.PinnedTag = event.RoomTagFavourite
	// A view-once picture is opened in WhatsApp only.
	cfg.DisableViewOnce = true
	// Status updates are not chats.
	cfg.EnableStatusBroadcast = false
	cfg.HistorySync.DispatchWait = 15 * time.Second
	// History as Beeper has it (bridge-manager's whatsapp template asks for a full sync too), but a year, not five, so a
	// first sync ends sooner: the phone sends up to a year at the link, and the backfill queue (bridges.go) puts it in the chats.
	cfg.HistorySync.RequestFullSync = true
	cfg.HistorySync.FullSyncConfig.DaysLimit = 365
	cfg.HistorySync.FullSyncConfig.SizeLimit = 512
	cfg.HistorySync.FullSyncConfig.StorageQuota = 16384
	// When what the phone sent at the link ends and WhatsApp says more remains on the phone, the backfill queue asks the
	// phone for older messages of that chat (the phone must be online). The full sync alone can stay small.
	cfg.HistorySync.BackwardsOnDemand = true
	if err := cfg.PostProcess(); err != nil {
		return nil, err
	}
	return &Connector{wa}, nil
}
