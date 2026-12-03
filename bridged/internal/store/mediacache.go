package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
)

// Cached is a file of the media cache (internal/mediacache): media a network gives on request.
type Cached struct {
	MXC  string
	File string
	Mime string
	Size int64
	// UsedMS is when it was last shown.
	UsedMS int64
}

// GetCached reads a cache entry. ErrNotFound when the media is not in the cache.
func (s *Store) GetCached(ctx context.Context, mxc string) (*Cached, error) {
	var c Cached
	err := s.db.QueryRowContext(ctx, `SELECT mxc, file, mime, size, used_ms FROM media_cache WHERE mxc = ?`, mxc).Scan(&c.MXC, &c.File, &c.Mime, &c.Size, &c.UsedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &c, err
}

// PutCached records a file in the cache (replacing an entry for the same media).
func (s *Store) PutCached(ctx context.Context, c Cached) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO media_cache (mxc, file, mime, size, used_ms) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (mxc) DO UPDATE SET file = excluded.file, mime = excluded.mime, size = excluded.size, used_ms = excluded.used_ms`,
		c.MXC, c.File, c.Mime, c.Size, c.UsedMS)
	return err
}

// TouchCached says the media was shown at ms.
func (s *Store) TouchCached(ctx context.Context, mxc string, ms int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE media_cache SET used_ms = ? WHERE mxc = ?`, ms, mxc)
	return err
}

// DropCached forgets a cache entry if it is still the one with that file (a replacement published since, under
// another file name, stays): its size and whether this call removed it (two callers forgetting the same entry
// at once: only one did). Its file is the caller's to delete.
func (s *Store) DropCached(ctx context.Context, mxc, file string) (int64, bool, error) {
	var size int64
	err := s.db.QueryRowContext(ctx, `DELETE FROM media_cache WHERE mxc = ? AND file = ? RETURNING size`, mxc, file).Scan(&size)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return size, err == nil, err
}

// CachedFiles are every cache entry (for reconciling the cache directory with its index at start).
func (s *Store) CachedFiles(ctx context.Context) ([]Cached, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT mxc, file, mime, size, used_ms FROM media_cache`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Cached
	for rows.Next() {
		var c Cached
		if err = rows.Scan(&c.MXC, &c.File, &c.Mime, &c.Size, &c.UsedMS); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MediaBytes are the bytes the media budget counts: the cache's files, and the files of messages saved
// before direct media (legacy: they cannot be fetched again). Avatars and uploads not yet sent are not
// counted (one per person or chat; uploads go within a day).
func (s *Store) MediaBytes(ctx context.Context) (cached, legacy int64, err error) {
	if err = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(size), 0) FROM media_cache`).Scan(&cached); err != nil {
		return 0, 0, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(size), 0) FROM media WHERE room_id <> '' AND path <> ''`).Scan(&legacy)
	return cached, legacy, err
}

// Evictable is a file the media budget may remove: a legacy message file (Legacy, by its path) or a cache
// entry (by its file name in the cache directory).
type Evictable struct {
	MXC    string
	Path   string
	Size   int64
	Legacy bool
}

// Evictables are the next files to remove, oldest first: with `legacy`, legacy message files before any cache
// entry (they are older than direct media), then cache entries least recently shown first. `limit` of each.
func (s *Store) Evictables(ctx context.Context, limit int, legacy bool) ([]Evictable, error) {
	var out []Evictable
	if legacy {
		rows, err := s.db.QueryContext(ctx, `SELECT mxc, path, size FROM media WHERE room_id <> '' AND path <> '' ORDER BY created_ms LIMIT ?`, limit)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			e := Evictable{Legacy: true}
			if err = rows.Scan(&e.MXC, &e.Path, &e.Size); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, e)
		}
		rows.Close()
	}
	rows, err := s.db.QueryContext(ctx, `SELECT mxc, file, size FROM media_cache ORDER BY used_ms LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e Evictable
		if err = rows.Scan(&e.MXC, &e.Path, &e.Size); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ForgetLegacyFile records that a legacy message file was removed for the media budget: the media is
// still known (its message shows it was there) but no longer served (MEDIA_UNAVAILABLE). Whether this call
// forgot it (another may have at once).
func (s *Store) ForgetLegacyFile(ctx context.Context, mxc string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE media SET path = '' WHERE mxc = ? AND path <> ''`, mxc)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// unsignedRef is exactly a direct-media reference made before references were signed (2026-11-12,
// hachi-bridged 334b7ab to 3b53f0f): mxc://hachi.local/d_<network>.<base64url ID>, no MAC.
var unsignedRef = regexp.MustCompile(`^mxc://hachi\.local/d_[a-z0-9]+\.[A-Za-z0-9_-]+$`)

// unsignedRefsDone marks CollectUnsignedRefs as run. "_v2": a run of the first version (which read references
// out of message text, where anyone can write one) is not trusted and is done again.
const unsignedRefsDone = "unsigned_media_refs_collected_v3"

// CollectUnsignedRefs records, once, every unsigned direct-media reference the store holds where only a bridge
// writes one: a message's media fields (its url, file, thumbnail, the link previews' pictures, and the same in
// an edit's new content), chats', members' and people's pictures, and the media cache's keys; never a string
// that only appears in a message's words (anyone can write a reference there, naming any media ID). Any other
// unsigned reference is refused. How many it recorded (0 when it ran before).
func (s *Store) CollectUnsignedRefs(ctx context.Context) (int, error) {
	if s.Meta(ctx, unsignedRefsDone) != "" {
		return 0, nil
	}
	found := map[string]bool{}
	keep := func(v string) {
		if unsignedRef.MatchString(v) {
			found[v] = true
		}
	}
	scan := func(q string, each func(string)) error {
		rows, err := s.db.QueryContext(ctx, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v string
			if err = rows.Scan(&v); err != nil {
				return err
			}
			each(v)
		}
		return rows.Err()
	}
	like := ` LIKE '%mxc://hachi.local/d\_%' ESCAPE '\'`
	err := scan(`SELECT content FROM events WHERE content`+like, func(v string) {
		for _, uri := range contentRefs(v) {
			keep(uri)
		}
	})
	for _, q := range []string{
		`SELECT avatar FROM rooms WHERE avatar` + like,
		`SELECT avatar FROM members WHERE avatar` + like,
		`SELECT avatar FROM people WHERE avatar` + like,
	} {
		if err == nil {
			err = scan(q, keep)
		}
	}
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// The list is made again from these fields alone, whatever an earlier run of it held: nothing it did not find
	// in them now stays allowed (the cache's own keys are not a source: a key is only what was once asked for).
	if _, err = tx.ExecContext(ctx, `DELETE FROM media_unsigned`); err != nil {
		return 0, err
	}
	for m := range found {
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO media_unsigned (mxc) VALUES (?)`, m); err != nil {
			return 0, err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, '1') ON CONFLICT (key) DO UPDATE SET value = '1'`, unsignedRefsDone); err != nil {
		return 0, err
	}
	return len(found), tx.Commit()
}

// mediaFields is where a message's content (and an edit's new content) holds media a bridge put there.
type mediaFields struct {
	URL  string `json:"url"`
	File *struct {
		URL string `json:"url"`
	} `json:"file"`
	Info *struct {
		ThumbnailURL  string `json:"thumbnail_url"`
		ThumbnailFile *struct {
			URL string `json:"url"`
		} `json:"thumbnail_file"`
	} `json:"info"`
	Previews []struct {
		Image      string `json:"og:image"`
		Encryption *struct {
			URL string `json:"url"`
		} `json:"beeper:image:encryption"`
	} `json:"com.beeper.linkpreviews"`
	NewContent *mediaFields `json:"m.new_content"`
}

// contentRefs are the media URLs in a message's media fields (its words are not looked at).
func contentRefs(content string) []string {
	var c mediaFields
	if json.Unmarshal([]byte(content), &c) != nil {
		return nil
	}
	var out []string
	for f := &c; f != nil; f = f.NewContent {
		out = append(out, f.URL)
		if f.File != nil {
			out = append(out, f.File.URL)
		}
		if f.Info != nil {
			out = append(out, f.Info.ThumbnailURL)
			if f.Info.ThumbnailFile != nil {
				out = append(out, f.Info.ThumbnailFile.URL)
			}
		}
		for _, p := range f.Previews {
			out = append(out, p.Image)
			if p.Encryption != nil {
				out = append(out, p.Encryption.URL)
			}
		}
	}
	return out
}

// IsUnsignedRef tells an unsigned direct-media reference recorded by CollectUnsignedRefs.
func (s *Store) IsUnsignedRef(ctx context.Context, mxc string) bool {
	var one int
	return s.db.QueryRowContext(ctx, `SELECT 1 FROM media_unsigned WHERE mxc = ?`, mxc).Scan(&one) == nil
}

// DropCachedPrefix forgets every cache entry whose mxc:// URL starts with `prefix` (one network's media, when an
// account of it is removed): the entries forgotten, whose files are the caller's to delete.
func (s *Store) DropCachedPrefix(ctx context.Context, prefix string) ([]Cached, error) {
	rows, err := s.db.QueryContext(ctx, `DELETE FROM media_cache WHERE substr(mxc, 1, ?) = ? RETURNING mxc, file, size`, len(prefix), prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Cached
	for rows.Next() {
		var c Cached
		if err = rows.Scan(&c.MXC, &c.File, &c.Size); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
