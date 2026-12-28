package imessage

import (
	"bytes"
	"encoding/binary"
	"strings"
	"unicode/utf8"
)

// objectChar stands in a message's text where a file is (U+FFFC); fffdChar where an app's part is.
const objectChar = "\ufffc"

// decodeBody reads the text of a message's attributedBody: an NSAttributedString in Apple's old "typedstream"
// archive. Messages leaves the text column empty for many messages (12,700 of 46,700 on the Mac this was
// measured on), so this is the only place their words are.
//
// Only the string is wanted: the first NSString (or NSMutableString) in the archive. Its bytes come after its
// class (…"NSString" 01 94|95 84 01 '+'), as a length and UTF-8. A length is one byte below 0x80, or 0x81 and
// two bytes, or 0x82 and four, little-endian. ok is false for anything else, never a guess.
func decodeBody(b []byte) (text string, ok bool) {
	at := bytes.Index(b, []byte("NSString"))
	if at < 0 || !bytes.Contains(b[:min(len(b), 16)], []byte("streamtyped")) {
		return "", false
	}
	rest := b[at+len("NSString"):]
	// The class's version and its reference: a few bytes, then the type encoding "+" (one byte long).
	mark := bytes.Index(rest[:min(len(rest), 12)], []byte{0x84, 0x01, '+'})
	if mark < 0 {
		return "", false
	}
	rest = rest[mark+3:]
	if len(rest) == 0 {
		return "", false
	}
	n, rest := int(rest[0]), rest[1:]
	switch {
	case n < 0x80:
	case n == 0x81 && len(rest) >= 2:
		n, rest = int(binary.LittleEndian.Uint16(rest)), rest[2:]
	case n == 0x82 && len(rest) >= 4:
		n, rest = int(binary.LittleEndian.Uint32(rest)), rest[4:]
	default:
		return "", false
	}
	if n < 0 || n > len(rest) || !utf8.Valid(rest[:n]) {
		return "", false
	}
	return string(rest[:n]), true
}

// messageText is a message's words: the text column, or the archive when that is empty; without the characters that
// stand for its files.
func messageText(text string, body []byte) string {
	if text == "" {
		text, _ = decodeBody(body)
	}
	text = strings.ReplaceAll(text, objectChar, "")
	text = strings.ReplaceAll(text, "\ufffd", "")
	return strings.TrimSpace(text)
}
