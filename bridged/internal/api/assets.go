package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/mediaproxy"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/ids"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/localmatrix"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/mediacache"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// upload is POST /v1/assets/upload: multipart file (+ fileName, mimeType), at most 25 MiB.
func (a *API) upload(w http.ResponseWriter, r *http.Request) error {
	ct := r.Header.Get("Content-Type")
	if mt, _, err := mime.ParseMediaType(ct); err != nil || mt != "multipart/form-data" {
		return bad("Body must be multipart/form-data")
	}
	if r.ContentLength > MaxUpload+64<<10 {
		return &HTTPError{http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "File too large (max 25 MiB)"}
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxUpload+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		return bad("Body must be multipart/form-data")
	}
	uri, mediaID := localmatrix.MediaURI()
	path := filepath.Join(a.Store.MediaDir(), mediaID)
	var size int64
	var fileName, mimeType, partName, partType string
	gotFile := false
	defer func() {
		if !gotFile {
			_ = os.Remove(path)
		}
	}()
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				return &HTTPError{http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "File too large (max 25 MiB)"}
			}
			return bad("Body is not valid multipart/form-data")
		}
		switch part.FormName() {
		case "file":
			if gotFile {
				return bad("Only one file per upload")
			}
			f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			size, err = io.Copy(f, io.LimitReader(part, MaxUpload+1))
			_ = f.Close()
			gotFile = true
			if err != nil {
				gotFile = false
				var mbe *http.MaxBytesError
				if errors.As(err, &mbe) {
					return &HTTPError{http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "File too large (max 25 MiB)"}
				}
				return bad("Upload interrupted")
			}
			if size > MaxUpload {
				gotFile = false
				return &HTTPError{http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "File too large (max 25 MiB)"}
			}
			// An empty file is never sent: a network takes it and the other side gets media that cannot open.
			if size == 0 {
				gotFile = false
				return bad("The file is empty")
			}
			partName, partType = part.FileName(), part.Header.Get("Content-Type")
		case "fileName", "mimeType":
			v, _ := io.ReadAll(io.LimitReader(part, 4096))
			if part.FormName() == "fileName" {
				fileName = string(v)
			} else {
				mimeType = string(v)
			}
		default:
			return bad("Unknown field " + part.FormName())
		}
	}
	if !gotFile {
		return bad("file is required")
	}
	if fileName == "" {
		fileName = partName
	}
	if fileName == "" {
		fileName = "file"
	}
	fileName = filepath.Base(strings.ReplaceAll(fileName, "\\", "/"))
	if mimeType == "" && partType != "" && partType != "application/octet-stream" {
		mimeType = partType
	}
	if mimeType == "" {
		mimeType = sniff(path)
	}
	if err = a.Store.PutMedia(r.Context(), store.Media{MXC: string(uri), Path: path, Mime: mimeType, Name: fileName, Size: size}); err != nil {
		return err
	}
	up := store.Upload{ID: ids.Random("upload_"), MXC: string(uri), Name: fileName, Mime: mimeType, Size: size}
	if err = a.Store.PutUpload(r.Context(), up); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"uploadID": up.ID, "srcURL": up.MXC, "fileName": up.Name, "mimeType": up.Mime, "fileSize": up.Size})
	return nil
}

func sniff(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return "application/octet-stream"
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := io.ReadFull(f, buf)
	return http.DetectContentType(buf[:n])
}

// serveAsset is GET /v1/assets/serve?url=mxc://hachi.local/<id>, with mediacache.JPEG after it for the picture as a JPEG.
// Only our own media are served (never a file:// path), with Range support.
func (a *API) serveAsset(w http.ResponseWriter, r *http.Request) error {
	raw := r.URL.Query().Get("url")
	if raw == "" {
		return bad("url is required")
	}
	if !strings.HasPrefix(raw, "mxc://"+ids.ServerName+"/") {
		return notFound("Asset")
	}
	raw, jpeg := strings.CutSuffix(raw, mediacache.JPEG)
	if localmatrix.IsDirect(raw) {
		return a.serveDirect(w, r, raw, jpeg)
	}
	m, err := a.Store.GetMedia(r.Context(), raw)
	if errors.Is(err, store.ErrNotFound) {
		return notFound("Asset")
	} else if err != nil {
		return err
	}
	// Removed for the media budget (saved before direct media: it cannot be fetched again).
	if m.Path == "" {
		return mediaGone()
	}
	if !jpeg || a.Media == nil {
		return serveFile(w, r, m.Path, m.Mime)
	}
	f, mime, err := a.Media.OpenJPEG(r.Context(), raw, func(context.Context) (*os.File, string, error) {
		f, err := os.Open(m.Path)
		return f, m.Mime, err
	})
	if errors.Is(err, os.ErrNotExist) {
		return notFound("Asset")
	} else if err != nil {
		return err
	}
	defer f.Close()
	return serveOpen(w, r, f, mime)
}

// mediaGone: the network no longer gives this media (or it was removed for the media budget). The connector
// sees a 404, as for any asset that is not there; the code says why.
func mediaGone() error {
	return &HTTPError{http.StatusNotFound, "MEDIA_UNAVAILABLE", "This media is no longer available"}
}

// serveDirect serves a network's media by reference: the media cache's file, fetched from the network the
// first time it is shown (internal/mediacache).
func (a *API) serveDirect(w http.ResponseWriter, r *http.Request, uri string, jpeg bool) error {
	b := a.directBridge(uri)
	if b == nil || a.Media == nil {
		return notFound("Asset")
	}
	// Opened inside the cache's coordination: a file evicted between finding and opening it is fetched again.
	open := func(ctx context.Context) (*os.File, string, error) {
		f, e, err := a.Media.Open(ctx, uri, func(ctx context.Context) (mediaproxy.GetMediaResponse, error) { return b.Matrix.Download(ctx, uri) })
		if err != nil {
			return nil, "", err
		}
		return f, e.Mime, nil
	}
	var f *os.File
	var mime string
	var err error
	if jpeg {
		f, mime, err = a.Media.OpenJPEG(r.Context(), uri, open)
	} else {
		f, mime, err = open(r.Context())
	}
	if err != nil {
		out := directError(err)
		var he *HTTPError
		if errors.As(out, &he) && he.Status >= 500 {
			a.Log.Warn().Err(err).Str("network", b.Net.Name).Str("code", he.Code).Msg("Could not get media from the network")
		}
		return out
	}
	defer f.Close()
	return serveOpen(w, r, f, mime)
}

// ForgetMedia removes a network's cached media (an account of it removed or logged out: a reference does not
// say which account it is of, so the network's other accounts fetch theirs again when shown).
func (a *API) ForgetMedia(ctx context.Context, b *bridges.Bridge) {
	if a.Media == nil {
		return
	}
	// The JPEGs of saved files too ("m": MediaURI), of whichever account: they are made again when shown.
	for _, prefix := range []string{localmatrix.DirectPrefixOf(b.Net.Name), "mxc://" + ids.ServerName + "/m"} {
		if _, err := a.Media.Forget(ctx, prefix); err != nil {
			b.Log.Err(err).Msg("Failed to remove the media of a removed account")
		}
	}
}

// directBridge is the bridge a direct-media URI belongs to (nil when none here gives media by reference).
func (a *API) directBridge(uri string) *bridges.Bridge {
	name := localmatrix.DirectNetwork(uri)
	for _, b := range a.Bridges {
		if b.Net.Name == name {
			return b
		}
	}
	return nil
}

// directError says why a network's media could not be had: gone (it no longer has it, or asks for it to be
// re-requested from the phone and the phone did not give it), too large, the account signed out, or the
// network failing (a retry may work).
func directError(err error) error {
	var re mautrix.RespError
	switch {
	case errors.Is(err, localmatrix.ErrBadReference):
		return notFound("Asset")
	case errors.Is(err, mediacache.ErrUnavailable):
		return &HTTPError{http.StatusServiceUnavailable, "MEDIA_CACHE_UNAVAILABLE", "The media cache could not start"}
	case errors.Is(err, mediacache.ErrTooLarge), errors.Is(err, mediadl.ErrTooLargeFile):
		return &HTTPError{http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", fmt.Sprintf("This media is too large (max %d MiB)", MaxMedia>>20)}
	case errors.As(err, &re) && (re.ErrCode == mautrix.MNotFound.ErrCode || re.ErrCode == "COM.BEEPER.MEDIA_RELOAD_NEEDED"):
		return mediaGone()
	case errors.Is(err, bridgev2.ErrNotLoggedIn), errors.Is(err, mediacache.ErrForgotten):
		return &HTTPError{http.StatusConflict, "ACCOUNT_UNAVAILABLE", "The account of this media is not connected"}
	case errors.Is(err, context.DeadlineExceeded):
		return &HTTPError{http.StatusGatewayTimeout, "TIMEOUT", "The network took too long to give this media"}
	case errors.Is(err, context.Canceled):
		return err
	default:
		return &HTTPError{http.StatusBadGateway, "MEDIA_FETCH_FAILED", "The network did not give this media"}
	}
}

// serveFile serves a stored file with its type, with Range support.
func serveFile(w http.ResponseWriter, r *http.Request, path, ctype string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return notFound("Asset")
	} else if err != nil {
		return err
	}
	defer f.Close()
	return serveOpen(w, r, f, ctype)
}

// serveOpen serves an open file with its type, with Range support.
func serveOpen(w http.ResponseWriter, r *http.Request, f *os.File, ctype string) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	ct := ctype
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", info.ModTime(), f)
	return nil
}
