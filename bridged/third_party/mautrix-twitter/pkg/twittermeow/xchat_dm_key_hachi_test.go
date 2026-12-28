package twittermeow

// Hachi test (bridged/third_party/README.md, task #419): a 1:1 X Chat conversation with no key gets one that both
// people can open, signed by this account, without the key itself in the request; the first send then goes with a null
// conversation token. A person X says can't be messaged gets no key.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-twitter/pkg/twittermeow/cookies"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/crypto"
	"go.mau.fi/mautrix-twitter/pkg/twittermeow/data/payload"
)

// hachiKeyStore keeps this account's signing key and the conversation key.
type hachiKeyStore struct {
	*crypto.NoOpKeyStore
	own *crypto.SigningKeyPair
	key *crypto.ConversationKey
}

func (s *hachiKeyStore) GetOwnSigningKey(context.Context) (*crypto.SigningKeyPair, error) {
	return s.own, nil
}
func (s *hachiKeyStore) PutConversationKey(_ context.Context, k *crypto.ConversationKey) error {
	s.key = k
	return nil
}
func (s *hachiKeyStore) GetLatestConversationKey(context.Context, string) (*crypto.ConversationKey, error) {
	if s.key == nil {
		return nil, crypto.ErrKeyNotFound
	}
	return s.key, nil
}

func hachiKeyPair(t *testing.T) (*ecdsa.PrivateKey, string, string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := crypto.EncodePublicKeySPKI(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return k, pub, base64.StdEncoding.EncodeToString(k.D.FillBytes(make([]byte, 32)))
}

func hachiDMKeyClient(t *testing.T, canDM bool) (c *Client, store *hachiKeyStore, private map[string]string, posted func() []byte) {
	t.Helper()
	signing, _, _ := hachiKeyPair(t)
	_, selfPub, selfPriv := hachiKeyPair(t)
	_, otherPub, otherPriv := hachiKeyPair(t)
	private = map[string]string{"111": selfPriv, "222": otherPriv}
	store = &hachiKeyStore{own: &crypto.SigningKeyPair{UserID: "111", KeyVersion: "7", SigningKey: signing}}
	user := func(id, pub string) string {
		return fmt.Sprintf(`{"rest_id":%q,"result":{"chat_permissions":{"can_dm_on_xchat":%v},"get_public_keys":{"public_keys_with_token_map":[{"public_key_with_metadata":{"version":"9","public_key":{"public_key":%q}}},{"public_key_with_metadata":{"version":"10","public_key":{"public_key":%q}}}]}}}`, id, canDM, "old", pub)
	}
	var last []byte
	c, bodies := hachiSendClient(t, func(_ int, r *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(r.URL.Path, "AddEncryptedConversationKeysMutation"):
			return hachiReply(r, 200, `{"data":{"xchat_add_encrypted_conversation_key":{"__typename":"Ok"}}}`)
		case strings.Contains(r.URL.Path, "GetPublicKeysQuery"):
			return hachiReply(r, 200, `{"data":{"user_results_by_rest_ids":[`+user("111", selfPub)+`,`+user("222", otherPub)+`]}}`)
		case strings.Contains(r.URL.Path, "ConversationData"):
			return hachiReply(r, 200, `{"data":{"get_inbox_page_conversation_data":{"items":[{"conversation_detail":{"conversation_id":"111:222"}}]}}}`)
		}
		return hachiReply(r, 200, `{"data":{}}`)
	})
	keep := c.HTTP
	c = NewClient(cookies.NewCookies(map[string]string{"twid": "u%3D111"}), store, zerolog.Nop())
	c.HTTP = keep
	return c, store, private, func() []byte {
		for _, b := range bodies() {
			if strings.Contains(b, "AddEncryptedConversationKeysMutation") {
				last = []byte(b)
			}
		}
		return last
	}
}

func TestHachiDMKeyIsMadeForBothPeople(t *testing.T) {
	ctx := context.Background()
	c, store, private, posted := hachiDMKeyClient(t, true)
	if err := c.CreateXChatDMKey(ctx, "111:222"); err != nil {
		t.Fatal(err)
	}
	if store.key == nil || len(store.key.Key) != 32 || store.key.ConversationID != "111:222" {
		t.Fatalf("stored key %+v", store.key)
	}
	body := posted()
	var sent payload.AddEncryptedConversationKeysMutationPayload
	if err := json.Unmarshal(body, &sent); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	v := sent.Variables
	if v.ConversationID != "111:222" || v.ConversationKeyVersion != store.key.KeyVersion || len(v.ConversationParticipantKeys) != 2 || len(v.ActionSignatures) != 1 {
		t.Fatalf("variables %+v", v)
	}
	for _, k := range v.ConversationParticipantKeys {
		opened, err := crypto.UnwrapConversationKey(k.EncryptedConversationKey, private[k.UserID])
		if err != nil || !bytes.Equal(opened, store.key.Key) || k.PublicKeyVersion != "10" {
			t.Errorf("%s can't open the key with their newest key (version %s): %v", k.UserID, k.PublicKeyVersion, err)
		}
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		if bytes.Contains(body, []byte(enc.EncodeToString(store.key.Key))) {
			t.Error("the key itself is in the request")
		}
	}
	// A second call keeps the key.
	first := store.key
	if err := c.CreateXChatDMKey(ctx, "111:222"); err != nil || store.key != first {
		t.Errorf("made another key (%v)", err)
	}
}

func TestHachiNoDMKeyForSomeoneXDoesNotAllow(t *testing.T) {
	c, store, _, posted := hachiDMKeyClient(t, false)
	if err := c.CreateXChatDMKey(context.Background(), "111:222"); !errors.Is(err, ErrCantDMOnXChat) {
		t.Errorf("err = %v", err)
	}
	if store.key != nil || posted() != nil {
		t.Error("a key was made")
	}
	for _, id := range []string{"222:333", "g123", "111:222:333"} {
		if err := c.CreateXChatDMKey(context.Background(), id); err == nil {
			t.Errorf("%s: want an error", id)
		}
	}
}

func TestHachiFirstSendGoesWithoutAToken(t *testing.T) {
	c, store, _, _ := hachiDMKeyClient(t, true)
	if err := c.CreateXChatDMKey(context.Background(), "111:222"); err != nil || store.key == nil {
		t.Fatal(err)
	}
	var send string
	c.HTTP = &http.Client{Transport: hachiRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "SendMessage") {
			b := new(bytes.Buffer)
			_, _ = b.ReadFrom(r.Body)
			send = b.String()
		}
		return hachiReply(r, 200, `{"data":{}}`)
	})}
	_, _ = c.SendEncryptedMessage(context.Background(), SendEncryptedMessageOpts{ConversationID: "111:222", MessageID: "m", Text: "hello"})
	if !strings.Contains(send, `"conversation_token":null`) || strings.Contains(send, "hello") {
		t.Errorf("send %q", send)
	}
}
