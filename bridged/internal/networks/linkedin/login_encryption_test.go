package linkedin_test

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
)

// bodyKeeper answers the login page and keeps what was posted to it.
type bodyKeeper struct {
	page string
	body *[]byte
}

func (k bodyKeeper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet {
		*k.body, _ = io.ReadAll(req.Body)
		req.Body = io.NopCloser(strings.NewReader(""))
	}
	posted := false
	return loginPage{k.page, &posted}.RoundTrip(req)
}

// Since mid December 2026 LinkedIn's login page names an encryption for its password field (AES-GCM, the key under RSA-OAEP).
// Sent any other way, a right password is answered "Wrong email or password." (task #570). The page's text is cut into chunks
// anywhere, also inside the public key.
func TestPasswordIsEncryptedAsTheLoginPageAsks(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	pub := base64.StdEncoding.EncodeToString(der)
	const nonce, created = "FBBOO345tgPSdMdb", 1797971129066
	field := `2:["$","$L1",null,{"valueStateKey":{"key":{"value":{"$case":"id","id":"p"}}},"passwordEncryptionData":{` +
		`"encryptionScheme":"EncryptionScheme_AES_GCM_RSA_2048_OAEP_SHA256_v2",` +
		`"publicKey":{"expression":{"$case":"stringValue","stringValue":"` + pub + `"}},` +
		`"nonce":{"expression":{"$case":"stringValue","stringValue":"` + nonce + `"}},` +
		`"nonceCreationTimestamp":{"expression":{"$case":"signedLongValue","signedLongValue":"$n1797971129066"}}}}]` + "\n"
	rows := loginRow + field
	cut := strings.Index(rows, pub) + 100
	first, _ := json.Marshal(rows[:cut])
	second, _ := json.Marshal(rows[cut:])
	page := `<script id="rehydrate-data">window.__como_rehydration__ = [` + string(first) + `,` + string(second) + `]</script>`

	var body []byte
	const password = "made-up pässword"
	_, _ = linkedingo.NewPasswordLoginClient(&http.Client{Transport: bodyKeeper{page, &body}}).Login(context.Background(), "probe@example.invalid", password)

	var sent struct {
		States []struct{ Key, Value string }
	}
	if err := json.Unmarshal(body, &sent); err != nil {
		t.Fatalf("nothing readable was submitted: %v", err)
	}
	value := ""
	for _, s := range sent.States {
		if s.Key == "p" {
			value = s.Value
		}
	}
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(raw) < 256 {
		t.Fatalf("the password was not sent encrypted (%d bytes, %v)", len(raw), err)
	}
	aesKey, err := rsa.DecryptOAEP(sha256.New(), nil, key, raw[:256], nil)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(aesKey)
	gcm, _ := cipher.NewGCM(block)
	iv, _ := base64.StdEncoding.DecodeString(nonce)
	plain, err := gcm.Open(nil, iv, raw[256:], nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := binary.BigEndian.Uint64(plain[:8]); got != created {
		t.Errorf("nonce time = %d, want %d", got, uint64(created))
	}
	if got := string(plain[8:]); got != password {
		t.Errorf("LinkedIn would read another password than was typed")
	}
}
