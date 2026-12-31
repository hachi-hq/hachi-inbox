// Package logcode takes the people and chats out of a log line: every ID in it becomes a short code. The chat networks'
// libraries write IDs on most of their lines, and on many networks an ID is a phone number (task #626).
//
// The same ID always gets the same code in one inbox, wherever it stands: `+1555...`, `1555...@s.whatsapp.net` and
// `@local-whatsapp_1555...:hachi.local` show one code, so a chat can be followed through the log. The code is an HMAC
// with a random key kept in the inbox's data directory: a plain hash of a phone number is found by trying every number.
//
// It works on the finished line, not on the libraries' calls, so that what they add later, their errors' texts and a
// crash's message are covered too. An ID is found by its form (seven digits or more, an email address, LinkedIn's IDs)
// or by the name of the field it is in (portal_id, sender, username: idKey).
package logcode

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const keySize = 32

// Coder makes the codes of one inbox.
type Coder struct{ key []byte }

// New reads the key, or makes it. With an error the Coder works too, with a key of its own that is gone at the next start.
func New(keyFile string) (*Coder, error) {
	key, err := loadKey(keyFile)
	if err != nil {
		key = make([]byte, keySize)
		_, _ = rand.Read(key)
	}
	return &Coder{key: key}, err
}

func loadKey(path string) ([]byte, error) {
	if path == "" {
		return nil, errors.New("no file for the key")
	}
	key, err := os.ReadFile(path)
	if err == nil && len(key) == keySize {
		return key, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// None yet, or not a whole one. Written beside it first: a stop halfway leaves no short key.
	key = make([]byte, keySize)
	if _, err = rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*") // 0600
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(key); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return nil, fmt.Errorf("keep the key: %w", err)
	}
	return key, nil
}

var codeText = base32.NewEncoding("abcdefghijkmnpqrstuvwxyz23456789").WithPadding(base32.NoPadding)

// Code is an ID's code: "#" and eight letters or digits.
func (c *Coder) Code(id string) string {
	m := hmac.New(sha256.New, c.key)
	m.Write([]byte(id))
	return "#" + codeText.EncodeToString(m.Sum(nil)[:5])
}

const (
	when  = `\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d(?:\.\d+)?`
	room  = `[!$][A-Za-z0-9_-]{22,}(?::[a-z0-9.-]+)?` // ours are plain hashes of the chat's and the message's ID (package ids)
	user  = `@?local-[a-z0-9]+_[A-Za-z0-9._=+/-]+(?:@[A-Za-z0-9.-]+)?(?::hachi\.local)?`
	email = `[\pL\pN._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`
	// A number written out, with its country or as in North America, or just digits.
	number = `\+\d(?:[ ().\x{a0}\x{202f}-]{0,2}\d){6,14}|\(?\d{3}\)?[ .\x{a0}-]\d{3}[ .-]\d{4}|\d{7,}`
	// LinkedIn's people and chats.
	linkedIn = `AC[a-z]AA[A-Za-z0-9_-]{8,}|2-[A-Za-z0-9+/_-]{16,}=*`
	word     = `[\pL\pN_][\pL\pN_-]*`
	ids      = when + `|(` + room + `)|(` + user + `)|(` + email + `)|(` + number + `)|(` + linkedIn + `)`
)

var (
	// key=value, key="value" or "key":"value", also with the quotes escaped once more; a list of plain values is one value.
	reText = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_.-]*)(=|\\*"\s*:\s*)(\[[^\[\]{}]*\]|"(?:[^"\\]|\\.)*"|\\+"[^"]*"|[^\s,"\[\]{}\\]+)|` + ids)
	// In a field that holds an ID every word is one, whatever its form.
	reID     = regexp.MustCompile(ids + `|(` + word + `)`)
	reBridge = regexp.MustCompile(`^local-[a-z]+$`)
	reNumber = regexp.MustCompile(`^-?\d+(\.\d+)?[a-zµ]*$`)

	// idKey: fields that hold who or which chat. The connector's are written likeThisID.
	idKey = regexp.MustCompile(`(?:^|_)(?:id|ids|igid|fbid|jid|jids|lid|pn|mxid|urn|username|sender|receiver|recipient|participants?|identifier|phone|phone_number|email|remote_name)$|[a-z](?:ID|IDs|Id|Ids|JID|Jid|URN|Urn)$`)
	// nameKey: fields that hold who or which chat when they hold words; a plain number there is a count (a table's rows).
	// Any field that ends in "name" is one, unless it is in notName: a field a library adds later is covered at once.
	nameKey = regexp.MustCompile(`^(?:user|chat|channel|group|portal|handle|contact_point|user_input|triggered_by_user|address|title|topic)$|names?$`)
	// notName: names of a program's things. TestNameFields finds the ones the libraries log.
	notName = regexp.MustCompile(`^(?:cookie_names|error_name|field_name|header_names|hostname|loop_name|patch_name|queuename|reference_name|(?:.+_)?server_name|stream_name|struct_name|type_name)$`)
	// notID: names of a machine's things that idKey would take.
	notID = regexp.MustCompile(`(?:^|_)(?:txn|request|req|trace|realm|session|emoji)_id$|^requestID$`)
	// countKey: fields whose plain numbers are no IDs.
	countKey = regexp.MustCompile(`(?:^|_)(?:bytes|size|length|len|count|duration|ms|ts|timestamp|took|version)$|[a-z](?:Ms|Bytes)$`)
)

// known are words in IDs that say what kind it is, not who.
var known = map[string]bool{"urn": true, "li": true, "fsd_profile": true, "fs_miniprofile": true, "fsd_company": true, "member": true, "msg_conversation": true,
	"msg_message": true, "msg_messagingparticipant": true, "messagingthread": true, "s": true, "whatsapp": true, "net": true, "g": true, "us": true, "lid": true,
	"c": true, "newsletter": true, "broadcast": true, "status": true, "hosted": true, "bot": true, "msgr": true, "user": true, "channel": true, "chat": true,
	"sms": true, "imessage": true, "me": true, "hachi": true, "local": true, "null": true, "true": true, "false": true, "nil": true}

// whatsAppHosts are what stands after the @ of an ID of WhatsApp's or Messenger's.
var whatsAppHosts = map[string]bool{"s.whatsapp.net": true, "g.us": true, "c.us": true, "hosted.lid": true}

// Line is the line with a code for every ID in it.
func (c *Coder) Line(line string) string { return c.text(line) }

func (c *Coder) text(s string) string {
	return replace(reText, s, func(m []string) string {
		if m[1] == "" {
			return c.id(m[0], m[4:9])
		}
		key, value := m[1], m[3]
		switch snake := strings.ToLower(key); {
		case countKey.MatchString(key) && reNumber.MatchString(value):
		case (idKey.MatchString(key) || idKey.MatchString(snake)) && !notID.MatchString(key), nameKey.MatchString(snake) && !notName.MatchString(snake) && !reNumber.MatchString(value):
			value = replace(reID, value, func(m []string) string {
				if w := m[6]; w != "" {
					if len(w) < 2 && !isLetterDigit(value) || known[strings.ToLower(w)] || reBridge.MatchString(w) {
						return w
					}
					return c.Code(w)
				}
				return c.id(m[0], m[1:6])
			})
		default:
			value = c.text(value)
		}
		return key + m[2] + value
	})
}

// isLetterDigit: the whole value is that one letter or digit.
func isLetterDigit(value string) bool { return len(strings.Trim(value, `"\`)) == 1 }

// id is what stands for one match of ids: which of its groups matched says what it is.
func (c *Coder) id(all string, group []string) string {
	switch {
	case group[0] != "":
		hash, host, _ := strings.Cut(group[0][1:], ":")
		return group[0][:1] + c.Code(hash) + colon(host)
	case group[1] != "":
		return c.user(group[1])
	case group[2] != "":
		name, host, _ := strings.Cut(group[2], "@")
		if whatsAppHosts[host] {
			return c.text(name) + "@" + host
		}
		return c.Code(strings.ToLower(group[2]))
	case group[3] != "":
		digits := strings.Map(func(r rune) rune {
			if r < '0' || r > '9' {
				return -1
			}
			return r
		}, group[3])
		if strings.HasPrefix(group[3], "+") {
			return "+" + c.Code(digits)
		}
		return c.Code(digits)
	case group[4] != "":
		return c.Code(group[4])
	}
	return all // a time
}

func colon(host string) string {
	if host == "" {
		return ""
	}
	return ":" + host
}

// user is one of our user or account IDs, `@local-<network>_<the network's ID, encoded>:hachi.local`.
func (c *Coder) user(s string) string {
	network, rest, _ := strings.Cut(s, "_")
	rest, isUser := strings.CutSuffix(rest, ":hachi.local")
	network += "_"
	if isUser {
		return network + c.inUser(decode(rest)) + ":hachi.local"
	}
	return network + c.inUser(decode(rest))
}

// inUser codes the network's ID in one of ours, as it is coded where it stands alone.
func (c *Coder) inUser(id string) string {
	return replace(reID, id, func(m []string) string {
		if w := m[6]; w != "" {
			if known[strings.ToLower(w)] {
				return w
			}
			return c.Code(w)
		}
		return c.id(m[0], m[1:6])
	})
}

// decode undoes id.EncodeUserLocalpart (mautrix, not imported here: hachi-supervise stays small). What is not of that
// form stays as it is.
func decode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '=' && i+2 < len(s):
			raw, err := hex.DecodeString(s[i+1 : i+3])
			if err != nil {
				b.WriteByte(s[i])
				continue
			}
			b.Write(raw)
			i += 2
		case s[i] == '_' && i+1 < len(s) && s[i+1] >= 'a' && s[i+1] <= 'z':
			i++
			b.WriteByte(s[i] - 0x20)
		case s[i] == '_' && i+1 < len(s) && s[i+1] == '_':
			i++
			b.WriteByte('_')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// replace is ReplaceAllStringFunc with the groups.
func replace(re *regexp.Regexp, s string, f func(m []string) string) string {
	found := re.FindAllStringSubmatchIndex(s, -1)
	if found == nil {
		return s
	}
	var b strings.Builder
	at := 0
	m := make([]string, re.NumSubexp()+1)
	for _, loc := range found {
		for i := range m {
			m[i] = ""
			if loc[2*i] >= 0 {
				m[i] = s[loc[2*i]:loc[2*i+1]]
			}
		}
		b.WriteString(s[at:loc[0]])
		b.WriteString(f(m))
		at = loc[1]
	}
	b.WriteString(s[at:])
	return b.String()
}
