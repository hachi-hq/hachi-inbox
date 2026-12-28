package imessage

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// normalHandle is one form for an address: an email in lower case, a phone number without its spaces.
func normalHandle(h string) string {
	h = strings.TrimSpace(h)
	if strings.Contains(h, "@") {
		return strings.ToLower(h)
	}
	if phoneRE.MatchString(h) {
		return strings.Map(func(r rune) rune {
			if r == '+' || (r >= '0' && r <= '9') {
				return r
			}
			return -1
		}, h)
	}
	return h
}

var phoneRE = regexp.MustCompile(`^\+?[\d\s().\-\x{a0}]{3,24}$`)

// identifiers are an address as bridgev2 names it: the page and the connector read phone numbers and emails from it.
func identifiers(handle string) []string {
	switch {
	case strings.Contains(handle, "@"):
		return []string{"mailto:" + handle}
	case phoneRE.MatchString(handle):
		return []string{"tel:" + handle}
	}
	return nil
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// book is the owner's Contacts: names by address. Full Disk Access opens the Contacts databases too. With the Messages
// folder alone (macOS 27.3) they stay closed, also when the owner allows Contacts: then Hachi Inbox asks macOS for the
// names and writes them beside the marker (NamesFile).
type book struct {
	exact map[string]string // email, or every digit of a number
	tail  map[string]string // a number's last ten digits ("" when two people share them)
}

// name is the contact's name for an address, or "". A number saved without its country code matches by its last ten digits.
func (b *book) name(handle string) string {
	if b == nil {
		return ""
	}
	if strings.Contains(handle, "@") {
		return b.exact[handle]
	}
	d := digits(handle)
	if n := b.exact[d]; n != "" {
		return n
	}
	if len(d) >= 10 {
		return b.tail[d[len(d)-10:]]
	}
	return ""
}

func (b *book) add(address, name string) {
	if strings.Contains(address, "@") {
		b.exact[strings.ToLower(strings.TrimSpace(address))] = name
		return
	}
	d := digits(address)
	if len(d) < 3 {
		return
	}
	b.exact[d] = name
	if len(d) >= 10 {
		t := d[len(d)-10:]
		if was, ok := b.tail[t]; ok && was != name {
			name = ""
		}
		b.tail[t] = name
	}
}

// contactFiles are the Contacts databases: one of the Mac's own and one for each account (iCloud, Google…).
func contactFiles(dir string) []string {
	out, _ := filepath.Glob(filepath.Join(dir, "Sources", "*", "AddressBook-v22.abcddb"))
	return append(out, filepath.Join(dir, "AddressBook-v22.abcddb"))
}

// contactsStamp changes when Contacts were changed.
func contactsStamp(dir, names string) (last time.Time) {
	for _, f := range append(contactFiles(dir), names) {
		for _, p := range []string{f, f + "-wal"} {
			if st, err := os.Stat(p); err == nil && st.ModTime().After(last) {
				last = st.ModTime()
			}
		}
	}
	return
}

// readContacts reads every database it can; one it cannot read costs its names only (numbers stay numbers).
func readContacts(ctx context.Context, dir, names string) *book {
	b := &book{exact: map[string]string{}, tail: map[string]string{}}
	readNamesFile(names, b)
	for _, f := range contactFiles(dir) {
		if _, err := os.Stat(f); err != nil {
			continue
		}
		readContactsFile(ctx, f, b)
	}
	return b
}

// readNamesFile reads what Hachi Inbox wrote (hosting/mac/Sources/InboxCore/Names.swift).
func readNamesFile(path string, b *book) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var cards []struct {
		First, Last, Nick, Org string
		To                     []string
	}
	if json.Unmarshal(raw, &cards) != nil {
		return
	}
	for _, c := range cards {
		if name := contactName(c.First, c.Last, c.Nick, c.Org); name != "" {
			for _, to := range c.To {
				b.add(to, name)
			}
		}
	}
}

func readContactsFile(ctx context.Context, path string, b *book) {
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: path}).EscapedPath(), RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(2000)"}).String())
	if err != nil {
		return
	}
	defer db.Close()
	for _, q := range []string{
		`SELECT p.ZFULLNUMBER, COALESCE(r.ZFIRSTNAME, ''), COALESCE(r.ZLASTNAME, ''), COALESCE(r.ZNICKNAME, ''), COALESCE(r.ZORGANIZATION, '') FROM ZABCDPHONENUMBER p JOIN ZABCDRECORD r ON r.Z_PK = p.ZOWNER WHERE p.ZFULLNUMBER IS NOT NULL`,
		`SELECT p.ZADDRESS, COALESCE(r.ZFIRSTNAME, ''), COALESCE(r.ZLASTNAME, ''), COALESCE(r.ZNICKNAME, ''), COALESCE(r.ZORGANIZATION, '') FROM ZABCDEMAILADDRESS p JOIN ZABCDRECORD r ON r.Z_PK = p.ZOWNER WHERE p.ZADDRESS IS NOT NULL`,
	} {
		rows, err := db.QueryContext(ctx, q)
		if err != nil {
			continue
		}
		for rows.Next() {
			var address, first, last, nick, org string
			if rows.Scan(&address, &first, &last, &nick, &org) != nil {
				continue
			}
			if name := contactName(first, last, nick, org); name != "" {
				b.add(address, name)
			}
		}
		_ = rows.Close()
	}
}

// contactName is a card's name as Contacts shows it: a Chinese, Japanese or Korean name with the family name first and no space.
func contactName(first, last, nick, org string) string {
	first, last = strings.TrimSpace(first), strings.TrimSpace(last)
	if first != "" && last != "" && cjkRE.MatchString(first) && cjkRE.MatchString(last) {
		return last + first
	}
	for _, n := range []string{strings.TrimSpace(first + " " + last), strings.TrimSpace(nick), strings.TrimSpace(org)} {
		if n != "" {
			return n
		}
	}
	return ""
}

var cjkRE = regexp.MustCompile(`^[\p{Han}\p{Hangul}\p{Hiragana}\p{Katakana}]+$`)
