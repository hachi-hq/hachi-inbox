package bridges

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/id"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Task #626: a removed account's people go too, from store.db and from the network's own database.
//
//  1. When the owner removes an account (RemoveLogin), the people only its chats named are deleted from store.db and
//     blanked in bridgev2's ghost table. Their ghost rows stay: bridgev2 keeps ghosts in memory and its messages refer
//     to them, so a row deleted while it runs would take messages with it, or fail the next message of that person.
//  2. At the next start after a removal, before anything connects, what is left goes too (BeforeLogins). A ghost row's ID
//     alone can be a phone number (iMessage), and the libraries' tables hold more of them. A network without any account
//     has all of it cleared (clearLeftovers), with what earlier removals left. On one that has an account, the ghost rows
//     the removal emptied are deleted where nothing refers to them (deleteEmptied). Not covered there: the libraries'
//     tables (sharedTables), as nothing says which account a row in them came from, and the one that is there may need it.
//  3. On a network no account was removed from since, what earlier removals left is only counted and logged, once every
//     account has started (CountLeftovers). With ClearLeftovers on, one without any account is cleared all the same.
//
// Logs say how many, never who.

// clearedTables are the tables of a network's database that hold something of its accounts, chats or people, cleared
// when the network has no account left. Children before the rows they refer to. Every other table must be in
// keptTables: a test opens each network's database and fails on a table in neither, as a library's update may bring.
var clearedTables = map[string][]string{
	"": { // bridgev2's own: every network
		"backfill_task", "disappearing_message", "reaction", "message", "user_portal", "portal", "ghost", "public_media", "encrypted_direct_media",
	},
	"whatsapp": append([]string{
		"whatsapp_avatar_cache", "whatsapp_history_sync_message", "whatsapp_history_sync_conversation", "whatsapp_history_sync_notification",
		"whatsapp_media_backfill_request", "whatsapp_poll_option_id",
	}, whatsmeowTables...),
	"messenger": append(slices.Clone(metaTables), whatsmeowTables...),
	"instagram": metaTables,
	"telegram": {
		"telegram_access_hash", "telegram_channel_state", "telegram_file", "telegram_phone_number", "telegram_topic", "telegram_user_state", "telegram_username",
	},
}

// whatsmeowTables are the WhatsApp library's (Messenger's encrypted chats use it too). whatsmeow_lid_map (phone numbers)
// and whatsmeow_privacy_tokens do not go with the device's row; the others do.
var whatsmeowTables = []string{
	"whatsmeow_lid_map", "whatsmeow_privacy_tokens", "whatsmeow_app_state_mutation_macs", "whatsmeow_app_state_sync_keys", "whatsmeow_app_state_version",
	"whatsmeow_chat_settings", "whatsmeow_contacts", "whatsmeow_event_buffer", "whatsmeow_identity_keys", "whatsmeow_message_secrets", "whatsmeow_nct_salt",
	"whatsmeow_pre_keys", "whatsmeow_retry_buffer", "whatsmeow_sender_keys", "whatsmeow_sessions", "whatsmeow_device",
}

var metaTables = []string{
	"meta_hybrid_thread", "meta_instagram_chat_id", "meta_instagram_reaction", "meta_instagram_seq_id", "meta_instagram_thread_id", "meta_instagram_user_id",
	"meta_instagram_web_push", "meta_poll", "meta_reconnection_state", "meta_thread", "meta_thread_cutover",
}

// keptTables stay when a network is cleared: the schemas' versions, kv_store (which upgrades ran), and the owner's row
// with what hangs on it: meta_instagram_login_device is the phone Instagram knows the owner signs in from, and signing in
// again from another one looks like a stranger's.
var keptTables = []string{"version", "whatsmeow_version", "whatsapp_version", "meta_version", "telegram_version", "kv_store", "user", "user_login", "meta_instagram_login_device"}

// LibraryTables are the tables of a network's database known here: cleared once it has no account, and kept.
func LibraryTables(network string) (cleared, kept []string) {
	return append(slices.Clone(clearedTables[network]), clearedTables[""]...), slices.Clone(keptTables)
}

// RemoveLogin logs an account out, deletes it with its chats, and then its people.
func (b *Bridge) RemoveLogin(ctx context.Context, login *bridgev2.UserLogin) {
	// To the end, also when whoever asked goes away.
	ctx = b.Log.WithContext(context.WithoutCancel(ctx))
	noted := b.Store.NoteLeaving(ctx, b.Net.BridgeID, string(login.ID), b.RemoteUser(login))
	if noted != nil {
		b.Log.Err(noted).Msg("Failed to note the people of an account being removed: they stay")
	}
	// Logs out on the network too, then deletes the login and its chats (CleanupOnLogout).
	login.Delete(ctx, status.BridgeState{StateEvent: status.StateLoggedOut, Reason: "LOGOUT"}, bridgev2.DeleteOpts{LogoutRemote: true, BlockingCleanup: true})
	if noted != nil {
		return
	}
	if err := b.forgetLogin(ctx, string(login.ID), b.blankGhost); err != nil {
		b.Log.Err(err).Msg("Failed to delete the people of a removed account; the next start tries again")
	}
}

// forgetLogin deletes the people noted for an account (store.NoteLeaving) once the account is gone, and
// leaves a note for the next start to delete the rest (store.Emptied). blank empties someone's ghost.
func (b *Bridge) forgetLogin(ctx context.Context, loginID string, blank func(ctx context.Context, user string) error) error {
	logins, err := b.savedLogins(ctx)
	if err != nil {
		return err
	}
	if slices.Contains(logins, loginID) {
		b.Log.Warn().Msg("An account being removed is still there: its people stay")
		return b.Store.DropLeaving(ctx, b.Net.BridgeID, loginID)
	}
	keep, err := b.ownProfiles(ctx, logins)
	if err != nil {
		return err
	}
	if err = b.finishRooms(ctx, loginID); err != nil {
		return err
	}
	// The ghosts first: someone who writes in another account's chat meanwhile is then looked up again by the network
	// (their ghost has no name), and ForgetPeople finds them there and keeps them.
	people, err := b.Store.LeavingPeople(ctx, b.Net.BridgeID, loginID, keep)
	if err != nil {
		return err
	}
	for _, user := range people {
		if err = blank(ctx, user); err != nil {
			return err
		}
	}
	n, err := b.Store.ForgetPeople(ctx, b.Net.BridgeID, loginID, keep, people)
	if err != nil {
		return err
	}
	b.Log.Info().Int("people", n.People).Int("pictures", n.Pictures).Msg("Deleted the people of a removed account")
	b.emptyLogs(ctx)
	return nil
}

// savedLogins are the accounts in the network's database, whatever their state (one that must sign in again, or that
// is paused, is there too).
func (b *Bridge) savedLogins(ctx context.Context) ([]string, error) {
	rows, err := b.db.Query(ctx, `SELECT id FROM user_login`)
	if err != nil {
		return nil, fmt.Errorf("read the accounts: %w", err)
	}
	logins, err := dbutil.NewRowIterWithError(rows, dbutil.ScanSingleColumn[string], err).AsList()
	if err != nil {
		return nil, fmt.Errorf("read the accounts: %w", err)
	}
	return logins, nil
}

// ownProfiles are the owner's own profiles on the accounts there are: shown whether or not a chat names them.
func (b *Bridge) ownProfiles(ctx context.Context, logins []string) ([]string, error) {
	if _, err := b.User(ctx); err != nil { // loads them
		return nil, err
	}
	var own []string
	for _, loginID := range logins {
		login := b.Login(loginID)
		if login == nil {
			return nil, errors.New("an account could not be loaded: who it is stays unknown")
		}
		own = append(own, b.RemoteUser(login))
	}
	return own, nil
}

// finishRooms deletes what chats a removed account still has: a stop came before its removal was done.
func (b *Bridge) finishRooms(ctx context.Context, loginID string) error {
	rooms, err := b.Store.RoomsOf(ctx, b.Net.BridgeID, loginID)
	if err != nil || len(rooms) == 0 {
		return err
	}
	portals, err := b.BR.GetAllPortals(ctx)
	if err != nil {
		return err
	}
	portals = slices.DeleteFunc(portals, func(p *bridgev2.Portal) bool { return p.Receiver != networkid.UserLoginID(loginID) })
	bridgev2.DeleteManyPortals(ctx, portals, nil)
	// A chat whose portal went before the stop is in store.db alone.
	if rooms, err = b.Store.RoomsOf(ctx, b.Net.BridgeID, loginID); err != nil {
		return err
	}
	for _, room := range rooms {
		if err = b.Matrix.BotIntent().DeleteRoom(ctx, id.RoomID(room), false); err != nil {
			return err
		}
	}
	return nil
}

// blankGhost empties bridgev2's profile of someone, in its memory and in the database, as it was before the network
// first told of them: whoever names them next has the profile fetched again.
func (b *Bridge) blankGhost(ctx context.Context, user string) error {
	userID, ok := b.Matrix.ParseGhostMXID(id.UserID(user))
	if !ok {
		return nil
	}
	ghost, err := b.BR.GetExistingGhostByID(ctx, userID)
	if err != nil || ghost == nil {
		return err
	}
	// UpdateInfo is the one way to hold the ghost's lock (a sync may be changing it).
	ghost.UpdateInfo(ctx, &bridgev2.UserInfo{ExtraUpdates: func(ctx context.Context, g *bridgev2.Ghost) bool {
		err = b.saveBlank(ctx, g.Ghost)
		return false
	}})
	return err
}

// blankSavedGhost is blankGhost before anything has connected: in the database alone. bridgev2 must not take the ghost
// into its memory then, as its row may go next, and the person's next message would refer to a row that is not there.
func (b *Bridge) blankSavedGhost(ctx context.Context, user string) error {
	userID, ok := b.Matrix.ParseGhostMXID(id.UserID(user))
	if !ok {
		return nil
	}
	ghost, err := b.BR.DB.Ghost.GetByID(ctx, userID)
	if err != nil || ghost == nil {
		return err
	}
	return b.saveBlank(ctx, ghost)
}

func (b *Bridge) saveBlank(ctx context.Context, g *database.Ghost) error {
	g.Name, g.NameSet = "", false
	g.AvatarID, g.AvatarHash, g.AvatarMXC, g.AvatarSet = "", [32]byte{}, "", false
	g.IsBot, g.Identifiers, g.ExtraProfile, g.ContactInfoSet = false, nil, nil, false
	g.Metadata = b.BR.DB.Ghost.MetaType()
	return b.BR.DB.Ghost.Update(ctx, g)
}

// emptyLogs overwrites what was deleted on the disk too. One that is not emptied now is at the next stop.
func (b *Bridge) emptyLogs(ctx context.Context) {
	if err := b.Store.EmptyLog(ctx); err != nil {
		b.Log.Warn().Err(err).Msg("Could not empty the store's write-ahead log after deleting people")
	}
	var busy, pages, done int
	if err := b.db.QueryRow(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &pages, &done); err != nil || busy != 0 {
		b.Log.Warn().Err(err).Int("busy", busy).Msg("Could not empty the network's write-ahead log after deleting people")
	}
}

// BeforeLogins finishes removals a stop interrupted, then deletes what is left of accounts removed since the last start
// (with ClearLeftovers, also of those removed earlier, on a network without an account). It runs once the databases are upgraded and before any account connects. Nothing here stops the start: what
// fails stays as it is.
func (b *Bridge) BeforeLogins(ctx context.Context) {
	leaving, err := b.Store.Leaving(ctx, b.Net.BridgeID)
	if err != nil {
		b.Log.Err(err).Msg("Failed to look for unfinished account removals")
		return
	}
	for _, loginID := range leaving {
		if err = b.forgetLogin(ctx, loginID, b.blankSavedGhost); err != nil {
			b.Log.Err(err).Msg("Failed to finish deleting the people of a removed account")
			return
		}
	}
	emptied, removed, err := b.Store.Emptied(ctx, b.Net.BridgeID)
	if err != nil {
		b.Log.Err(err).Msg("Failed to look for accounts removed since the last start")
		return
	}
	if !removed && !b.ClearLeftovers {
		return
	}
	logins, err := b.savedLogins(ctx)
	switch {
	case err != nil:
	case len(logins) == 0:
		err = b.clearLeftovers(ctx)
	case removed:
		err = b.deleteEmptied(ctx, emptied)
	}
	if err != nil {
		b.Log.Err(err).Msg("Failed to delete what removed accounts left behind: the next start tries again")
	}
}

// sharedTables hold phone numbers of every account of a network, and do not say whose.
var sharedTables = map[string]string{"whatsapp": "whatsmeow_lid_map", "messenger": "whatsmeow_lid_map", "telegram": "telegram_phone_number"}

// deleteEmptied deletes the ghost rows that removals emptied, on a network with an account: those still empty that no
// message, reaction or chat refers to. Only before anything has connected: bridgev2 has no ghost in memory then, and
// makes the row anew for whoever is named next.
func (b *Bridge) deleteEmptied(ctx context.Context, users []string) error {
	ghosts := []networkid.UserID{}
	for _, user := range users {
		if userID, ok := b.Matrix.ParseGhostMXID(id.UserID(user)); ok {
			ghosts = append(ghosts, userID)
		}
	}
	list, err := json.Marshal(ghosts)
	if err != nil {
		return err
	}
	var gone int64
	err = b.db.DoTxn(ctx, nil, func(ctx context.Context) error {
		// For each row deleted SQLite looks for what refers to it, and reads every message for that without an index:
		// about a minute for 1,000 people and 200,000 messages. Gone again before the commit.
		for _, q := range []string{`CREATE INDEX hachi_message_sender ON message (bridge_id, sender_id)`, `CREATE INDEX hachi_reaction_sender ON reaction (bridge_id, sender_id)`} {
			if _, err := b.db.Exec(ctx, q); err != nil {
				return err
			}
		}
		res, err := b.db.Exec(ctx, `DELETE FROM ghost WHERE bridge_id = $1 AND id IN (SELECT value FROM json_each($2))
			AND name = '' AND avatar_id = '' AND avatar_mxc = '' AND NOT contact_info_set AND COALESCE(identifiers, 'null') IN ('null', '[]')
			AND id NOT IN (SELECT sender_id FROM message WHERE bridge_id = $1)
			AND id NOT IN (SELECT sender_id FROM reaction WHERE bridge_id = $1)
			AND id NOT IN (SELECT other_user_id FROM portal WHERE bridge_id = $1 AND other_user_id IS NOT NULL)`, b.BR.ID, string(list))
		if err != nil {
			return fmt.Errorf("delete the emptied profiles: %w", err)
		}
		if gone, err = res.RowsAffected(); err != nil {
			return err
		}
		for _, q := range []string{`DROP INDEX hachi_message_sender`, `DROP INDEX hachi_reaction_sender`} {
			if _, err = b.db.Exec(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	log := b.Log.Info().Int64("rows", gone).Int("emptied", len(users))
	if table := sharedTables[b.Net.Name]; table != "" {
		var n int
		if err = b.db.QueryRow(ctx, `SELECT COUNT(*) FROM "`+table+`"`).Scan(&n); err != nil {
			return fmt.Errorf("count %s: %w", table, err)
		}
		log = log.Int("kept_"+table, n)
	}
	if err = b.Store.DropEmptied(ctx, b.Net.BridgeID); err != nil {
		return err
	}
	b.emptyLogs(ctx) // last: the note names them too
	log.Msg("Deleted the empty profiles of a removed account, the network has another account")
	return nil
}

// clearLeftovers deletes what removed accounts left on a network without an account (clearTables looks again).
func (b *Bridge) clearLeftovers(ctx context.Context) error {
	if empty, err := b.withoutChats(ctx); err != nil || !empty {
		return err
	}
	tables, rows, total, err := b.leftoverRows(ctx)
	if err != nil {
		return err
	}
	if total > 0 {
		if err = b.clearTables(ctx, tables); err != nil {
			return err
		}
	}
	n, err := b.Store.ForgetLeftovers(ctx, b.Net.BridgeID, b.Matrix.GhostPrefix())
	if err != nil {
		return err
	}
	if err = b.Store.DropEmptied(ctx, b.Net.BridgeID); err != nil {
		return err
	}
	if total > 0 || n != (store.Forgotten{}) {
		b.emptyLogs(ctx) // last: the note names them too
		b.Log.Info().Int("people", n.People).Int("pictures", n.Pictures).Int("rows", total).Dict("tables", rows).
			Msg("Deleted what removed accounts had left, no account on this network")
	}
	return nil
}

// CountLeftovers logs how much removed accounts left. It only reads, and is slow in a large store (every message is
// read): for the background, one network at a time.
func (b *Bridge) CountLeftovers(ctx context.Context) {
	if err := b.countLeftovers(ctx); err != nil && ctx.Err() == nil {
		b.Log.Err(err).Msg("Failed to count what removed accounts left behind")
	}
}

func (b *Bridge) countLeftovers(ctx context.Context) error {
	logins, err := b.savedLogins(ctx)
	if err != nil {
		return err
	}
	if len(logins) > 0 {
		// Whoever no chat names may be a contact of an account that is there: how many is all there is to know.
		keep, err := b.ownProfiles(ctx, logins)
		if err != nil {
			return err
		}
		n, err := b.Store.CountLeftovers(ctx, b.Net.BridgeID, b.Matrix.GhostPrefix(), keep, false)
		if err == nil && n.People > 0 {
			b.Log.Info().Int("accounts", len(logins)).Int("people", n.People).
				Msg("People no chat names (contacts, or left by removed accounts): kept, as the network has an account")
		}
		return err
	}
	if empty, err := b.withoutChats(ctx); err != nil || !empty {
		return err
	}
	n, err := b.Store.CountLeftovers(ctx, b.Net.BridgeID, b.Matrix.GhostPrefix(), nil, true)
	if err != nil {
		return err
	}
	_, rows, total, err := b.leftoverRows(ctx)
	if err != nil || total == 0 && n.People == 0 {
		return err
	}
	b.Log.Info().Int("people", n.People).Int("pictures", n.Pictures).Int("rows", total).Dict("tables", rows).
		Msg("Left by removed accounts, no account on this network: would be deleted (only counted in this version)")
	return nil
}

// withoutChats says whether a network without an account has no chat either, as it should be. With one, nothing of it is
// cleared.
func (b *Bridge) withoutChats(ctx context.Context) (bool, error) {
	rooms, err := b.Store.CountRooms(ctx, b.Net.BridgeID)
	if rooms > 0 {
		b.Log.Warn().Int("chats", rooms).Msg("Chats of a network without an account: nothing of it is cleared")
	}
	return rooms == 0, err
}

// leftoverRows are the tables a network without an account has cleared, and how many rows are in them.
func (b *Bridge) leftoverRows(ctx context.Context) (tables []string, rows *zerolog.Event, total int, err error) {
	tables, _ = LibraryTables(b.Net.Name)
	rows = zerolog.Dict()
	for _, t := range tables {
		var n int
		if err = b.db.QueryRow(ctx, `SELECT COUNT(*) FROM "`+t+`"`).Scan(&n); err != nil {
			return nil, nil, 0, fmt.Errorf("count %s: %w", t, err)
		}
		if n > 0 {
			rows.Int(t, n)
			total += n
		}
	}
	return tables, rows, total, nil
}

var errAccount = errors.New("the network has an account")

func (b *Bridge) clearTables(ctx context.Context, tables []string) error {
	err := b.db.DoTxn(ctx, nil, func(ctx context.Context) error {
		// Again, under the write lock.
		var n int
		if err := b.db.QueryRow(ctx, `SELECT COUNT(*) FROM user_login`).Scan(&n); err != nil {
			return err
		} else if n > 0 {
			return errAccount
		}
		for _, t := range tables {
			if _, err := b.db.Exec(ctx, `DELETE FROM "`+t+`"`); err != nil {
				return fmt.Errorf("clear %s: %w", t, err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Rows deleted before secure_delete was on are still in the file's free pages. It is nearly empty now, so it is
	// quickly written anew.
	if _, err = b.db.Exec(ctx, `VACUUM`); err != nil {
		b.Log.Warn().Err(err).Msg("Could not write the cleared database anew")
	}
	return nil
}
