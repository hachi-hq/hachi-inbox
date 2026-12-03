package messenger

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
)

func openKV(t *testing.T, path string) *database.KVQuery {
	t.Helper()
	raw, err := dbutil.NewWithDialect("file:"+path+"?_txlock=immediate", "sqlite3-fk-wal")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	db := database.New("local-messenger", database.MetaTypes{}, raw)
	if err = db.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	return db.KV
}

// Every sign-in of an inbox presents itself as the same phone, also after a restart: the device is made once and
// kept in the bridge's database. A stored device that cannot be read is replaced.
func TestLoginDeviceIsKept(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "messenger.db")
	kv := openKV(t, path)
	first, err := (&loginDevice{kv: kv}).get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.DeviceID == "" || first.FamilyDeviceID == "" || first.DeviceID == first.FamilyDeviceID || first.AttestationKey == nil {
		t.Fatalf("device: %+v", first)
	}
	again, err := (&loginDevice{kv: openKV(t, path)}).get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again.DeviceID != first.DeviceID || again.FamilyDeviceID != first.FamilyDeviceID || !again.AttestationKey.Equal(first.AttestationKey) {
		t.Fatalf("not the same phone: %+v vs %+v", again, first)
	}

	kv.Set(ctx, deviceKey, "{not json")
	fresh, err := (&loginDevice{kv: kv}).get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.DeviceID == first.DeviceID {
		t.Fatal("an unreadable device was not replaced")
	}
	if kept, _ := decodeDevice(kv.Get(ctx, deviceKey)); kept == nil || kept.DeviceID != fresh.DeviceID {
		t.Fatal("the replacement was not stored")
	}
}

// Facebook's refusal without a reason gets Hachi's words (same code and status); other errors are unchanged.
func TestLoginErrorRefused(t *testing.T) {
	in := bridgev2.RespError{ErrCode: "FI.MAU.META_UNINFORMATIVE_ERROR", Err: "Facebook rejected the login without providing a reason.", StatusCode: http.StatusBadRequest}
	var re bridgev2.RespError
	if !errors.As(loginError(in), &re) || re.Err != Refused.Error() || re.ErrCode != in.ErrCode || re.StatusCode != http.StatusBadRequest {
		t.Fatalf("refused: %+v", re)
	}
	other := bridgev2.RespError{ErrCode: "FI.MAU.META_CHECKPOINT_ERROR", Err: "x", StatusCode: http.StatusBadRequest}
	if got := loginError(other); !errors.Is(got, other) {
		t.Fatalf("other: %v", got)
	}
}
