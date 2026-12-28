package imessage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"
	"maunium.net/go/mautrix/mediaproxy"
)

// Files are given by reference (bridgev2's direct media): nothing is copied until someone looks at a picture.

func contentURI(s string) id.ContentURIString { return id.ContentURIString(s) }

func filePart(i int) networkid.PartID { return networkid.PartID("f" + strconv.Itoa(i)) }

// shown is a file's type and name as Hachi gives it: iPhone pictures (HEIC) as JPEG and voice messages (CAF) as M4A,
// since browsers show neither.
func (f *file) shown() (mime, name string) {
	mime, name = f.Mime, f.Name
	ext := strings.ToLower(filepath.Ext(name))
	switch {
	case mime == "image/heic" || mime == "image/heif" || mime == "image/heic-sequence" || ext == ".heic" || ext == ".heif":
		return "image/jpeg", strings.TrimSuffix(name, filepath.Ext(name)) + ".jpg"
	case mime == "audio/x-caf" || ext == ".caf":
		return "audio/mp4", strings.TrimSuffix(name, filepath.Ext(name)) + ".m4a"
	case mime == "":
		return "application/octet-stream", name
	}
	return mime, name
}

// gone: the file is not on this Mac (only in iCloud, or deleted).
func gone() error { return mautrix.MNotFound.WithMessage("This file is not on your Mac") }

func (c *Connector) SetUseDirectMedia() { c.direct = true }

// Download gives a file by its attachment GUID, from Messages' folder on this Mac.
func (c *Connector) Download(ctx context.Context, mediaID networkid.MediaID, _ map[string]string) (mediaproxy.GetMediaResponse, error) {
	db := c.messages()
	if db == nil {
		return nil, errNoAccess
	}
	f, err := db.file(ctx, string(mediaID))
	if err != nil {
		return nil, gone()
	}
	rd, mime, size, err := c.open(ctx, db, f)
	if err != nil {
		return nil, err
	}
	return &mediaproxy.GetMediaResponseData{Reader: rd, ContentType: mime, ContentLength: size}, nil
}

// tempFile is a file whose folder is removed when it is closed.
type tempFile struct {
	*os.File
	dir string
}

func (t *tempFile) Close() error { return errors.Join(t.File.Close(), os.RemoveAll(t.dir)) }

func (c *Connector) open(ctx context.Context, db *messagesDB, f *file) (io.ReadCloser, string, int64, error) {
	path, err := db.localPath(f)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", 0, gone()
	} else if err != nil {
		return nil, "", 0, err
	}
	mime, _ := f.shown()
	dir := ""
	if mime != f.Mime && f.Mime != "" {
		if dir, err = os.MkdirTemp("", "imessage-"); err != nil {
			return nil, "", 0, err
		}
		if path, err = c.mac.convert(ctx, path, dir, mime); err != nil {
			_ = os.RemoveAll(dir)
			return nil, "", 0, fmt.Errorf("converting a file: %w", err)
		}
	}
	in, err := os.Open(path)
	if err != nil {
		return nil, "", 0, err
	}
	st, err := in.Stat()
	if err != nil {
		_ = in.Close()
		return nil, "", 0, err
	}
	if dir != "" {
		return &tempFile{in, dir}, mime, st.Size(), nil
	}
	return in, mime, st.Size(), nil
}

// outbox is where a file waits for Messages to take it. Messages runs in a sandbox and cannot read the inbox's own
// folder; it can read its own.
func (db *messagesDB) outbox() string {
	return filepath.Join(filepath.Dir(db.path), "Attachments", "hachi")
}

// stage writes a file to send where Messages can read it. Messages keeps no copy of its own (measured on macOS 15.2: its
// attachment row names this very file), so a sent one is never removed.
func (db *messagesDB) stage(name string, data []byte) (path string, err error) {
	name = filepath.Base(strings.ReplaceAll(name, "\x00", ""))
	if name == "." || name == ".." || name == string(filepath.Separator) {
		name = "file"
	}
	if err = os.MkdirAll(db.outbox(), 0o700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(db.outbox(), "")
	if err != nil {
		return "", err
	}
	path = filepath.Join(dir, name)
	return path, os.WriteFile(path, data, 0o600)
}
