// Package httpfile serves a person's file over HTTP with the headers that
// keep a browser from running it: the type, inline only for the types a
// browser shows without running anything, a sandbox CSP, nosniff, a
// Content-Disposition with the file's name, Range, and a write deadline
// long enough for a large download.
//
// It holds the same rules as the file routes of internal/api (serveFileAs,
// disposition, contentDisposition, downloadDeadline, contentCSP), which
// keep their own copy for now: internal/api/httpfile_parity_test.go checks
// that both give the same headers, so they cannot drift. The version
// history (internal/history) serves old contents through this package.
package httpfile

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon/download"
)

// CSPs of a file answer: ContentCSP for the content shown in the browser,
// DownloadCSP for a download. They live in internal/addon/download, which
// the addons may import too.
const (
	ContentCSP  = download.ContentCSP
	DownloadCSP = download.DownloadCSP
)

// MinRate is the slowest download rate the write deadline allows, in bytes
// per second.
const MinRate = 64 << 10

// Headers say how a browser takes a file.
type Headers struct {
	ContentType, Disposition, CSP string
}

// Download is the headers of a download of a file called name.
func Download(name string) Headers {
	return Headers{ContentType: "application/octet-stream", Disposition: Attachment(name), CSP: DownloadCSP}
}

// Serve answers obj, a file of size bytes last changed at modified, with
// Range and conditional requests, as h says; always with nosniff and a
// private, no-cache Cache-Control. Several ranges are served as the whole
// file (they would be answered as multipart/byteranges, not as the type
// set). logger may be nil.
func Serve(w http.ResponseWriter, r *http.Request, obj io.ReadSeeker, size int64, modified time.Time, h Headers, logger *slog.Logger) {
	hd := w.Header()
	hd.Set("Content-Type", h.ContentType)
	hd.Set("Content-Disposition", h.Disposition)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", h.CSP)
	// A file's URL stays the same when it changes: never kept by a shared
	// cache, and checked again (Last-Modified) before each reuse.
	hd.Set("Cache-Control", "private, no-cache")
	// The server's WriteTimeout would cut a large download short.
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(Deadline(time.Now(), size)); err != nil && !errors.Is(err, http.ErrNotSupported) && logger != nil {
		logger.WarnContext(r.Context(), "extend the download deadline", slog.String("error", err.Error()))
	}
	if strings.Contains(r.Header.Get("Range"), ",") {
		r.Header.Del("Range")
	}
	http.ServeContent(w, r, "", modified, obj)
}

// Attachment is the Content-Disposition of a download.
func Attachment(name string) string { return download.Attachment(name) }

// Disposition is a Content-Disposition of kind (attachment or inline) for
// the file name (download.Disposition).
func Disposition(kind, name string) string { return download.Disposition(kind, name) }

// Deadline is when the download of size bytes started at now must be
// written by: a minute, plus the time to send it at MinRate, within a week.
func Deadline(now time.Time, size int64) time.Time {
	const most = 7 * 24 * time.Hour
	secs := size / MinRate
	if secs > int64(most/time.Second) {
		return now.Add(time.Minute + most)
	}
	return now.Add(time.Minute + time.Duration(secs)*time.Second)
}
