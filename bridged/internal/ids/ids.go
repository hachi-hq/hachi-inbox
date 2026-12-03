// Package ids makes the identifiers hachi-bridged hands out. Chat and message IDs are hashes of
// what the network calls them, so they stay the same across restarts and re-logins (HACHI keys
// snoozes, drafts and delegations by them).
package ids

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
)

// ServerName is the made-up homeserver every Matrix ID here lives on. Nothing resolves it.
const ServerName = "hachi.local"

// Provider is what Beeper calls bridges that run on this device.
const Provider = "local"

func hash(n int, parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return base64.RawURLEncoding.EncodeToString(sum[:n])
}

// Room is the chat ID of a portal: "!<hash>:hachi.local".
func Room(bridgeID, portalID, receiver string) string {
	return "!" + hash(18, "room", bridgeID, portalID, receiver) + ":" + ServerName
}

// Event is the message ID of one part of a network message.
func Event(roomID, messageID, partID string) string {
	return "$" + hash(24, "event", roomID, messageID, partID)
}

// Reaction is the event ID of one person's reaction on a message part.
func Reaction(roomID, messageID, partID, sender, emojiID string) string {
	return "$" + hash(24, "reaction", roomID, messageID, partID, sender, emojiID)
}

// Random is an unpredictable ID with a prefix ("$" for local events, "up_" for uploads).
func Random(prefix string) string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

// Account is the Beeper account ID of a bridge login: "local-whatsapp_<loginID>".
func Account(bridgeID, loginID string) string { return bridgeID + "_" + loginID }

// SplitAccount undoes Account for one of the given bridge IDs.
func SplitAccount(accountID string, bridgeIDs []string) (bridgeID, loginID string, ok bool) {
	for _, b := range bridgeIDs {
		if rest, found := strings.CutPrefix(accountID, b+"_"); found && rest != "" {
			return b, rest, true
		}
	}
	return "", "", false
}

// CounterBits is how many low bits of a sort key count events within one millisecond.
const CounterBits = 12

// SortKey packs a timestamp and a per-millisecond counter: ts_ms<<12 | counter.
func SortKey(tsMS int64, counter int64) int64 {
	return tsMS<<CounterBits | (counter & (1<<CounterBits - 1))
}

// SortKeyTS is the millisecond timestamp of a sort key.
func SortKeyTS(key int64) int64 { return key >> CounterBits }

// FormatSortKey is the decimal string the API shows.
func FormatSortKey(key int64) string { return strconv.FormatInt(key, 10) }
