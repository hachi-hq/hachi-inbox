package messagix

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/util/random"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/util/keys"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

// hachiMeta is Meta's registration as it is since 2026-12-03 (task:571): fb_register_v2 takes a new device,
// every other address, the device lookup fb_icdc_fetch too, answers 404. No request leaves the test.
type hachiMeta struct {
	paths []string
	form  url.Values
}

func (f *hachiMeta) RoundTrip(r *http.Request) (*http.Response, error) {
	f.paths = append(f.paths, r.URL.Host+r.URL.Path)
	body, _ := io.ReadAll(r.Body)
	code, answer := http.StatusNotFound, "404 Not Found"
	if r.URL.Path == "/v2/fb_register_v2" {
		f.form, _ = url.ParseQuery(string(body))
		code, answer = http.StatusOK, `{"icdc_success":false,"product":"msgr","status":200,"type":"new","wa_device_id":7}`
	}
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(answer)), Request: r}, nil
}

func TestHachiRegistersWithoutTheDeviceLookupMetaRemoved(t *testing.T) {
	for name, at := range map[string]struct {
		platform types.Platform
		host     string
	}{
		"facebook.com":           {types.Facebook, "reg-e2ee.facebook.com"},
		"messenger.com":          {types.Messenger, "reg-e2ee.facebook.com"},
		"Messenger Lite iOS":     {types.MessengerLiteIOS, "v.whatsapp.net"},
		"Messenger Lite Android": {types.MessengerLiteAndroid, "v.whatsapp.net"},
	} {
		t.Run(name, func(t *testing.T) {
			c := NewClient(&cookies.Cookies{Platform: at.platform}, zerolog.Nop(), &Config{})
			meta := &hachiMeta{}
			c.http.HTTP = &http.Client{Transport: meta}
			identity := keys.NewKeyPair()
			dev := &store.Device{IdentityKey: identity, SignedPreKey: identity.CreateSignedPreKey(1), RegistrationID: 42, AdvSecretKey: random.Bytes(32)}
			c.SetDevice(dev)
			if err := c.RegisterE2EE(context.Background(), 1234); err != nil {
				t.Fatalf("not registered: %v (asked %v)", err, meta.paths)
			}
			if len(meta.paths) != 1 || meta.paths[0] != at.host+"/v2/fb_register_v2" {
				t.Fatalf("asked %v", meta.paths)
			}
			if dev.ID == nil || dev.ID.User != "1234" || dev.ID.Device != 7 {
				t.Fatalf("device: %v", dev.ID)
			}
			for _, k := range []string{"fbid", "device_id", "e_regid", "e_keytype", "e_ident", "e_skey_id", "e_skey_val", "e_skey_sig"} {
				if meta.form.Get(k) == "" {
					t.Errorf("%s is missing", k)
				}
			}
			for _, k := range []string{"icdc_list", "icdc_ts", "icdc_seq", "ihash"} {
				if meta.form.Has(k) {
					t.Errorf("%s was sent: it came from the lookup", k)
				}
			}
		})
	}
}
