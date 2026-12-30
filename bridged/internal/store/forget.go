package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Task #626: the people of a removed account go with it. DeleteRoom does not do it: it also runs when one chat is
// deleted, and a contact outlives a chat.
//
// NoteLeaving writes down, before the account is deleted, who its chats name; ForgetPeople then deletes those nobody
// else's chat names, with their pictures. What was noted stays on disk (the leaving table) until that is done, so a
// stop in between is finished at the next start. Then a note of the removal stays there until a start has deleted what
// is left in the network's own database (Emptied, bridges.BeforeLogins).

// The kinds of rows in leaving.
const (
	leavingLogin   = "login" // one for each account, so that one without chats is noted too
	leavingPerson  = "person"
	leavingPicture = "picture"
	leavingEmptied = "emptied" // once the removal is done (Emptied); one without an ID for each account
)

// inRooms are the user IDs a set of rooms names, whatever for: members (who left too), who wrote or reacted, who read,
// and the other person of a direct chat. Takes the condition on rooms r.
func inRooms(where string) string {
	return besidesMessages(where) + `
		UNION SELECT e.sender FROM rooms r JOIN events e ON e.room_id = r.room_id WHERE ` + where
}

// besidesMessages is inRooms without who wrote: every message is read for that, which takes seconds in a large store.
func besidesMessages(where string) string {
	return `SELECT m.user_id AS id FROM rooms r JOIN members m ON m.room_id = r.room_id WHERE ` + where + `
		UNION SELECT x.sender FROM rooms r JOIN reactions x ON x.room_id = r.room_id WHERE ` + where + `
		UNION SELECT c.user_id FROM rooms r JOIN receipts c ON c.room_id = r.room_id WHERE ` + where + `
		UNION SELECT r.other_user FROM rooms r WHERE ` + where
}

// NoteLeaving notes the people and the pictures of an account's chats, before the account is deleted. `also` are
// people of it no chat may name (the owner's own profile there).
func (s *Store) NoteLeaving(ctx context.Context, bridgeID, loginID string, also ...string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM leaving WHERE bridge_id = ? AND login_id = ? AND kind <> '`+leavingEmptied+`'`, bridgeID, loginID); err != nil {
		return err
	}
	const into = `INSERT OR IGNORE INTO leaving (bridge_id, login_id, kind, id) `
	if _, err = tx.ExecContext(ctx, into+`VALUES (?1, ?2, ?3, '')`, bridgeID, loginID, leavingLogin); err != nil {
		return err
	}
	const its = `r.bridge_id = ?1 AND r.receiver = ?2`
	if _, err = tx.ExecContext(ctx, into+`SELECT ?1, ?2, ?3, id FROM (`+inRooms(its)+`) WHERE id <> ''`, bridgeID, loginID, leavingPerson); err != nil {
		return err
	}
	for _, id := range also {
		if _, err = tx.ExecContext(ctx, into+`VALUES (?1, ?2, ?3, ?4)`, bridgeID, loginID, leavingPerson, id); err != nil {
			return err
		}
	}
	// The people's own pictures are read from people when they go.
	if _, err = tx.ExecContext(ctx, into+`SELECT ?1, ?2, ?3, mxc FROM (
		SELECT r.avatar AS mxc FROM rooms r WHERE `+its+`
		UNION SELECT m.avatar FROM rooms r JOIN members m ON m.room_id = r.room_id WHERE `+its+`) WHERE mxc <> ''`, bridgeID, loginID, leavingPicture); err != nil {
		return err
	}
	return tx.Commit()
}

// Leaving are the accounts of a network noted and not yet done with.
func (s *Store) Leaving(ctx context.Context, bridgeID string) ([]string, error) {
	return queryStrings(ctx, s.db, `SELECT DISTINCT login_id FROM leaving WHERE bridge_id = ? AND kind <> '`+leavingEmptied+`'`, bridgeID)
}

// DropLeaving forgets what NoteLeaving noted, for an account that was not removed after all.
func (s *Store) DropLeaving(ctx context.Context, bridgeID, loginID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM leaving WHERE bridge_id = ? AND login_id = ? AND kind <> '`+leavingEmptied+`'`, bridgeID, loginID)
	return err
}

// Emptied are the people whose profiles in the network's own database removals emptied (ForgetPeople) and whose rows
// there a start has yet to delete, and whether there was a removal at all since the last start that did.
func (s *Store) Emptied(ctx context.Context, bridgeID string) (people []string, removed bool, err error) {
	ids, err := queryStrings(ctx, s.db, `SELECT DISTINCT id FROM leaving WHERE bridge_id = ? AND kind = '`+leavingEmptied+`'`, bridgeID)
	return slices.DeleteFunc(ids, func(id string) bool { return id == "" }), len(ids) > 0, err
}

// DropEmptied forgets the network's Emptied, once a start has deleted what they left.
func (s *Store) DropEmptied(ctx context.Context, bridgeID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM leaving WHERE bridge_id = ? AND kind = '`+leavingEmptied+`'`, bridgeID)
	return err
}

// LeavingPeople are the people of a removed account that no chat of the network names any more, `keep` left out.
func (s *Store) LeavingPeople(ctx context.Context, bridgeID, loginID string, keep []string) ([]string, error) {
	return leavingPeople(ctx, s.db, bridgeID, loginID, keep)
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func leavingPeople(ctx context.Context, q querier, bridgeID, loginID string, keep []string) ([]string, error) {
	// A user ID is of one network (its name is in it), so only that network's chats can name it.
	return queryStrings(ctx, q, `SELECT id FROM leaving WHERE bridge_id = ?1 AND login_id = ?2 AND kind = '`+leavingPerson+`'
		AND id NOT IN (`+inRooms(`r.bridge_id = ?1`)+`) AND id NOT IN (SELECT value FROM json_each(?3))`, bridgeID, loginID, jsonList(keep))
}

func jsonList(v []string) string {
	if v == nil {
		v = []string{}
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

// Forgotten is how much ForgetPeople or ForgetLeftovers deleted (or CountLeftovers found).
type Forgotten struct{ People, Pictures int }

// ForgetPeople deletes the people of a removed account that no chat names any more, and the pictures of its chats and
// its people that nothing shows any more. It looks again at who that is: someone who wrote in another account's chat
// since then stays. `keep` are people who stay whatever the chats say (the owner's profiles on the other accounts).
// What NoteLeaving noted goes with them, and in its place stays that there was a removal, and of whom the network's own
// profile was emptied: Emptied.
func (s *Store) ForgetPeople(ctx context.Context, bridgeID, loginID string, keep, emptied []string) (Forgotten, error) {
	return s.forget(ctx, bridgeID, func(q querier) (people, pictures []string, err error) {
		if people, err = leavingPeople(ctx, q, bridgeID, loginID, keep); err != nil {
			return nil, nil, err
		}
		pictures, err = queryStrings(ctx, q, `SELECT id FROM leaving WHERE bridge_id = ? AND login_id = ? AND kind = '`+leavingPicture+`'`, bridgeID, loginID)
		return people, pictures, err
	}, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM leaving WHERE bridge_id = ? AND login_id = ? AND kind <> '`+leavingEmptied+`'`, bridgeID, loginID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO leaving (bridge_id, login_id, kind, id)
			SELECT ?1, ?2, '`+leavingEmptied+`', value FROM json_each(?3) UNION SELECT ?1, ?2, '`+leavingEmptied+`', ''`, bridgeID, loginID, jsonList(emptied))
		return err
	})
}

// leftovers are the people of a network that no chat of it names: contacts of its accounts that have no chat, and
// whoever an account removed before this version left behind. Nothing says which is which.
func leftovers(ctx context.Context, q querier, bridgeID, userPrefix string, keep []string) ([]string, error) {
	return queryStrings(ctx, q, `SELECT user_id FROM people WHERE substr(user_id, 1, length(?2)) = ?2
		AND user_id NOT IN (`+inRooms(`r.bridge_id = ?1`)+`) AND user_id NOT IN (SELECT value FROM json_each(?3))`, bridgeID, userPrefix, jsonList(keep))
}

// CountLeftovers counts what ForgetLeftovers would delete, their pictures only if asked. userPrefix is what the
// network's user IDs start with. It only reads: writes go on meanwhile.
func (s *Store) CountLeftovers(ctx context.Context, bridgeID, userPrefix string, keep []string, pictures bool) (n Forgotten, err error) {
	s.longReadMu.Lock()
	defer s.longReadMu.Unlock()
	err = s.readTx(ctx, func(q querier) error {
		people, err := leftovers(ctx, q, bridgeID, userPrefix, keep)
		if n.People = len(people); err != nil || !pictures {
			return err
		}
		theirs, err := picturesOf(ctx, q, people, nil)
		n.Pictures = len(theirs)
		return err
	})
	return n, err
}

// ForgetLeftovers deletes every person of a network no chat of it names. Only for a network without any account.
func (s *Store) ForgetLeftovers(ctx context.Context, bridgeID, userPrefix string) (Forgotten, error) {
	return s.forget(ctx, bridgeID, func(q querier) ([]string, []string, error) {
		people, err := leftovers(ctx, q, bridgeID, userPrefix, nil)
		return people, nil, err
	}, nil)
}

// readTx reads several times from one moment of the store, without holding up writes (ReadOnly: _txlock is for the others).
func (s *Store) readTx(ctx context.Context, read func(q querier) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = read(tx)
	if readHook != nil {
		readHook()
	}
	return err
}

// readHook runs when a readTx has read, and still is in its transaction, in tests.
var readHook func()

// written is what messages brought while forget read the store: who wrote, and the pictures shown.
type written struct{ people, pictures map[string]bool }

// noteWritten tells a forget under way of a message about to be written, new or edited. The caller holds writeMu until
// that is committed. (A quote taken off a message brings nothing new.)
func (s *Store) noteWritten(sender, content string) {
	if s.written == nil {
		return
	}
	s.written.people[sender] = true
	if strings.Contains(content, namesItsWriter) {
		for _, uri := range mediaURI.FindAllString(content, -1) {
			s.written.pictures[uri] = true
		}
	}
}

func (s *Store) setWritten(w *written) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.written = w
}

// forget deletes the people and the pictures that pick chooses, where nothing names or shows them, in one transaction
// with `also` (may be nil). What takes long, reading every message, is done before that, while others write: under the
// write lock it looks again at the rest, and at the messages written meanwhile (noteWritten).
func (s *Store) forget(ctx context.Context, bridgeID string, pick func(q querier) (people, pictures []string, err error), also func(tx *sql.Tx) error) (Forgotten, error) {
	s.longReadMu.Lock()
	defer s.longReadMu.Unlock()
	// Before the read begins: a message is either in what it reads or in here.
	since := &written{people: map[string]bool{}, pictures: map[string]bool{}}
	s.setWritten(since)
	defer s.setWritten(nil)
	var people, pictures []string
	err := s.readTx(ctx, func(q querier) (err error) {
		if people, pictures, err = pick(q); err == nil {
			pictures, err = picturesOf(ctx, q, people, pictures)
		}
		return err
	})
	if err != nil {
		return Forgotten{}, err
	}
	n, files, err := s.deletePeople(ctx, bridgeID, people, pictures, since, also)
	if err != nil {
		return Forgotten{}, err
	}
	// A stop here leaves files no row names: CollectMedia deletes those.
	removeFiles(files)
	return n, nil
}

func (s *Store) deletePeople(ctx context.Context, bridgeID string, people, pictures []string, since *written, also func(tx *sql.Tx) error) (n Forgotten, files []string, err error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return n, nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM people WHERE user_id IN (SELECT value FROM json_each(?2))
		AND user_id NOT IN (`+besidesMessages(`r.bridge_id = ?1`)+`)`, bridgeID, jsonList(without(people, since.people)))
	if err != nil {
		return n, nil, err
	}
	gone, _ := res.RowsAffected()
	// Now that the people are gone: a picture of one who stayed is still in people.
	drop, err := unusedPictures(ctx, tx, nil, without(pictures, since.pictures))
	if err != nil {
		return n, nil, err
	}
	list := jsonList(drop)
	if files, err = queryStrings(ctx, tx, `SELECT path FROM media WHERE path <> '' AND mxc IN (SELECT value FROM json_each(?))`, list); err != nil {
		return n, nil, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM media WHERE mxc IN (SELECT value FROM json_each(?))`, list); err != nil {
		return n, nil, err
	}
	if also != nil {
		if err = also(tx); err != nil {
			return n, nil, err
		}
	}
	return Forgotten{People: int(gone), Pictures: len(drop)}, files, tx.Commit()
}

func without(list []string, those map[string]bool) []string {
	return slices.DeleteFunc(slices.Clone(list), func(v string) bool { return those[v] })
}

// picturesOf are the pictures of people, and those of `also`, that nothing shows once the people are gone. It reads
// every message when there is any.
func picturesOf(ctx context.Context, q querier, people, also []string) ([]string, error) {
	theirs, err := queryStrings(ctx, q, `SELECT DISTINCT avatar FROM people WHERE avatar <> '' AND user_id IN (SELECT value FROM json_each(?))`, jsonList(people))
	if err != nil {
		return nil, err
	}
	unused, err := unusedPictures(ctx, q, people, append(theirs, also...))
	if err != nil || len(unused) == 0 {
		return nil, err
	}
	shown, err := shownInMessages(ctx, q, unused)
	return without(unused, shown), err
}

// unusedPictures are those of the pictures no chat, member or person (`gone` left out) has. Only a picture (a file
// without a chat), and not one waiting to be sent. A message may still show it: shownInMessages.
func unusedPictures(ctx context.Context, q querier, gone, pictures []string) ([]string, error) {
	return queryStrings(ctx, q, `SELECT mxc FROM media WHERE mxc IN (SELECT value FROM json_each(?1)) AND room_id = ''
		AND mxc NOT IN (SELECT avatar FROM rooms) AND mxc NOT IN (SELECT avatar FROM members) AND mxc NOT IN (SELECT mxc FROM uploads)
		AND mxc NOT IN (SELECT avatar FROM people WHERE user_id NOT IN (SELECT value FROM json_each(?2)))`, jsonList(pictures), jsonList(gone))
}

// mediaURI is a file's reference wherever it stands in a message's content.
var mediaURI = regexp.MustCompile(`mxc://[A-Za-z0-9.-]+/[A-Za-z0-9._-]+`)

// namesItsWriter is in the content of a message that names its writer itself (com.beeper.per_message_profile: Telegram's
// and WhatsApp's channels and forwards). Only such a message has a person's picture.
const namesItsWriter = "per_message_profile"

// shownInMessages are those of the pictures a message shows.
func shownInMessages(ctx context.Context, q querier, pictures []string) (map[string]bool, error) {
	asked := make(map[string]bool, len(pictures))
	for _, mxc := range pictures {
		asked[mxc] = true
	}
	rows, err := q.QueryContext(ctx, `SELECT content FROM events WHERE instr(content, '`+namesItsWriter+`') > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	shown := map[string]bool{}
	for rows.Next() {
		var content string
		if err = rows.Scan(&content); err != nil {
			return nil, err
		}
		for _, uri := range mediaURI.FindAllString(content, -1) {
			if asked[uri] {
				shown[uri] = true
			}
		}
	}
	return shown, rows.Err()
}

// EmptyLog makes what was deleted unreadable on the disk too: the titles of deleted chats leave the title index, and
// the write-ahead log, which still holds the pages as they were, is written into the file and emptied. (The file's own
// pages are overwritten as rows go: secure_delete, in Open.) An error says it is not empty yet: a reader held it.
func (s *Store) EmptyLog(ctx context.Context) error {
	// A long read would hold the log, and this would wait for it with the write lock held.
	s.longReadMu.Lock()
	defer s.longReadMu.Unlock()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO chats_fts (chats_fts) VALUES ('optimize')`)
	var busy, pages, done int
	if e := s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &pages, &done); e != nil {
		return errors.Join(err, e)
	}
	if busy != 0 {
		return errors.Join(err, fmt.Errorf("the write-ahead log is in use (%d of %d pages written back)", done, pages))
	}
	return err
}
