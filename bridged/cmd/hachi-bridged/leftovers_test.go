package main

import (
	"context"
	"slices"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// Task #626: when a network's last account is gone, its database is cleared by a fixed list of tables. This fails when a
// library's update brings a table (or takes one away): say in internal/bridges/forget.go whether it is cleared or kept.
func TestEveryLibraryTableIsKnown(t *testing.T) {
	t.Setenv("HACHI_TELEGRAM_API_HASH", "0123456789abcdef0123456789abcdef") // Telegram opens with one; nothing connects
	ctx := context.Background()
	for name, network := range networks {
		if name == "fakenet" { // -tags testcontrol
			continue
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			st, err := store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			open := func() *bridges.Bridge {
				b, err := bridges.Open(network(), dir, st, zerolog.New(zerolog.NewTestWriter(t)).Level(zerolog.WarnLevel), bridges.Hooks{})
				if err != nil {
					t.Fatal(err)
				}
				b.ClearLeftovers = true
				if err = b.BR.StartConnectors(ctx); err != nil {
					t.Fatal(err)
				}
				return b
			}
			b := open()
			rows, err := b.BR.DB.Query(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
			tables, err := dbutil.NewRowIterWithError(rows, dbutil.ScanSingleColumn[string], err).AsList()
			if err != nil {
				t.Fatal(err)
			}
			cleared, kept := bridges.LibraryTables(name)
			for _, table := range tables {
				if slices.Contains(cleared, table) == slices.Contains(kept, table) {
					t.Errorf("table %s: cleared or kept? (exactly one of the lists in forget.go)", table)
				}
			}
			for _, table := range cleared {
				if !slices.Contains(tables, table) {
					t.Errorf("table %s is no longer there", table)
				}
			}

			// Rows that hang on no account: people's go, the owner's Instagram device stays.
			id := network().BridgeID
			gone := map[string]string{"ghost": `INSERT INTO ghost (bridge_id, id, name, avatar_id, avatar_hash, avatar_mxc, name_set, avatar_set, contact_info_set, is_bot, identifiers, metadata)
				VALUES ('` + id + `', 'ann', 'Ann', '', '', '', true, true, true, false, '[]', '{}')`}
			stay := map[string]string{"user": `INSERT INTO "user" (bridge_id, mxid) VALUES ('` + id + `', '@me:hachi.local')`}
			if slices.Contains(tables, "whatsmeow_lid_map") {
				gone["whatsmeow_lid_map"] = `INSERT INTO whatsmeow_lid_map (lid, pn) VALUES ('1', '15550001111')`
				gone["whatsmeow_privacy_tokens"] = `INSERT INTO whatsmeow_privacy_tokens (our_jid, their_jid, token, timestamp) VALUES ('a', 'b', x'00', 1)`
			}
			if slices.Contains(tables, "telegram_phone_number") {
				gone["telegram_phone_number"] = `INSERT INTO telegram_phone_number (phone_number, entity_id) VALUES ('15550001111', 1)`
				gone["telegram_username"] = `INSERT INTO telegram_username (username, entity_type, entity_id) VALUES ('ann', 'user', 1)`
			}
			if slices.Contains(tables, "meta_instagram_login_device") {
				gone["meta_instagram_user_id"] = `INSERT INTO meta_instagram_user_id (igid, fbid) VALUES ('1', 2)`
				stay["meta_instagram_login_device"] = `INSERT INTO meta_instagram_login_device (bridge_id, user_mxid, phone_id, device_id, advertising_id, android_device_id, machine_id)
					VALUES ('` + id + `', '@me:hachi.local', 'p', 'd', 'a', 'a', 'm')`
			}
			for _, q := range []map[string]string{stay, gone} {
				for _, table := range []string{"user", "ghost", "whatsmeow_lid_map", "whatsmeow_privacy_tokens", "telegram_phone_number", "telegram_username", "meta_instagram_user_id", "meta_instagram_login_device"} {
					if q[table] == "" {
						continue
					}
					if _, err = b.BR.DB.Exec(ctx, q[table]); err != nil {
						t.Fatalf("%s: %v", table, err)
					}
				}
			}
			b.BeforeLogins(ctx)
			count := func(table string) (n int) {
				if err := b.BR.DB.QueryRow(ctx, `SELECT COUNT(*) FROM "`+table+`"`).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			for table := range gone {
				if count(table) != 0 {
					t.Errorf("%s not cleared", table)
				}
			}
			for table := range stay {
				if count(table) != 1 {
					t.Errorf("%s cleared", table)
				}
			}
			b.Stop()
			open().Stop() // the cleared database opens again
		})
	}
}
