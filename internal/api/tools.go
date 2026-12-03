package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/tools"
)

// The Tools service (ffmpeg) reads a file by a URL of Orrby's internal
// listener (ORRBY_TOOLS_LISTEN, on the Compose's internal network only),
// never through /data. The URL holds a job token (internal/tools): one file
// at one version, two minutes at most, revoked when the job ends. The main
// listener never serves that route (newRouter answers 404 under /internal/).

// forwardHeaders are set by a reverse proxy, never by the Tools service,
// whose proxy forwards only Range and User-Agent: a request that carries one
// came through a proxy and is refused.
var forwardHeaders = []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip", "Via"}

// refusalWindow is how long refusals of the internal listener are counted
// into one log line.
const refusalWindow = time.Minute

// refusalLog logs the refusals of the internal listener with a bounded
// output: the first one of a window as it is, with its reason and caller,
// then one line at the end of the window with how many came after it and
// why. A caller that hammers the listener cannot fill the logs, and what it
// asked for is not logged (it may hold a token).
//
// It is not internal/logthrottle on purpose: that package keeps one window
// per key and the attributes of the last line only, while this one keeps a
// single window for every reason (one line however the caller varies its
// requests) and counts each reason in the summary.
type refusalLog struct {
	mu         sync.Mutex
	open       bool
	suppressed int
	reasons    map[string]int
	// window is refusalWindow unless a test sets another.
	window time.Duration
}

func (l *refusalLog) note(logger *slog.Logger, reason, method, remote string) {
	l.mu.Lock()
	if l.open {
		if l.reasons == nil {
			l.reasons = map[string]int{}
		}
		l.suppressed++
		l.reasons[reason]++
		l.mu.Unlock()
		return
	}
	l.open = true
	window := l.window
	if window <= 0 {
		window = refusalWindow
	}
	l.mu.Unlock()
	logger.Warn("tools: blob request refused", slog.String("reason", reason),
		slog.String("method", method), slog.String("remote", remote))
	time.AfterFunc(window, func() { l.flush(logger) })
}

// flush ends the window and logs the refusals it held back, if any.
func (l *refusalLog) flush(logger *slog.Logger) {
	l.mu.Lock()
	n, reasons := l.suppressed, l.reasons
	l.open, l.suppressed, l.reasons = false, 0, nil
	l.mu.Unlock()
	if n > 0 {
		logger.Warn("tools: more blob requests refused", slog.Int("count", n), slog.Any("reasons", reasons))
	}
}

// ToolsHandler is the handler of the internal listener. It serves only GET
// and HEAD of tools.BlobPath + a live token, with Range; anything else is a
// 404, the same for every reason, so a caller learns nothing. A refusal is
// logged with its reason, never with the token.
func (s *Server) ToolsHandler() http.Handler {
	return http.HandlerFunc(s.serveToolBlob)
}

func (s *Server) serveToolBlob(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	refuse := func(reason string) {
		s.toolsRefusals.note(s.logger, reason, r.Method, r.RemoteAddr)
		http.NotFound(w, r)
	}
	token, ok := strings.CutPrefix(r.URL.Path, tools.BlobPath)
	switch {
	case !ok || token == "" || strings.Contains(token, "/"):
		refuse("not a blob URL")
		return
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		refuse("method not allowed")
		return
	case r.URL.RawQuery != "":
		refuse("a query string")
		return
	}
	for _, h := range forwardHeaders {
		if r.Header.Get(h) != "" {
			refuse("forwarded by a proxy")
			return
		}
	}
	g, live, ok := s.tools.Tokens().Hold(token)
	if !ok {
		refuse("unknown, expired or revoked token")
		return
	}
	var obj io.ReadSeekCloser
	if g.Sample {
		obj = nopCloser{tools.Sample()}
	} else {
		n, err := s.q.GetNode(ctx, g.Node)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			refuse("the file is gone")
			return
		case err != nil:
			s.logger.ErrorContext(ctx, "tools: read the node of a token", slog.String("error", err.Error()))
			http.NotFound(w, r)
			return
		case !liveFile(n) || toolVersion(n) != g.Version || n.Size != g.Size:
			refuse("the file changed or was deleted since the token was issued")
			return
		}
		if obj, err = s.OpenNode(ctx, n); err != nil {
			s.logger.WarnContext(ctx, "tools: open the file of a token", slog.String("node", n.ID), slog.String("error", err.Error()))
			http.NotFound(w, r)
			return
		}
	}
	defer func() { _ = obj.Close() }()
	// What is opened must still be the size of the version the token is for
	// (a file of a mounted space can change on disk before the index sees it).
	if end, err := obj.Seek(0, io.SeekEnd); err != nil || (!g.Sample && end != g.Size) {
		refuse("the file on disk is not the size of the token's version")
		return
	}
	if _, err := obj.Seek(0, io.SeekStart); err != nil {
		refuse("the file cannot be read")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	// One range at a time, as for downloads: ffmpeg never asks for several.
	if strings.Contains(r.Header.Get("Range"), ",") {
		r.Header.Del("Range")
	}
	// The token is checked again before each read: once the job ends
	// (revoke) or the token expires, a request in progress stops sending.
	http.ServeContent(w, r, "", time.Time{}, liveReader{obj, live})
}

// errTokenGone stops a request in progress once its token is gone.
var errTokenGone = errors.New("tools: the job token was revoked or expired")

// liveReader reads the file of a token only while live says the token is
// alive.
type liveReader struct {
	io.ReadSeeker
	live func() bool
}

func (l liveReader) Read(p []byte) (int, error) {
	if !l.live() {
		return 0, errTokenGone
	}
	return l.ReadSeeker.Read(p)
}

type nopCloser struct{ io.ReadSeeker }

func (nopCloser) Close() error { return nil }

// liveFile reports whether n is a file with content that is not in the trash.
func liveFile(n store.Node) bool {
	return !n.IsDir && !n.DeletedAt.Valid && (n.ObjectKey.Valid || n.RelPath.Valid)
}

// toolVersion names the content of a file: a new upload changes its object
// key, a file of a mounted space changes its path, size or times on disk.
func toolVersion(n store.Node) string {
	return fmt.Sprintf("%d|%q|%q|%d|%d|%d", n.SpaceID, n.ObjectKey.String, n.RelPath.String, n.Size, n.Mtime.Int64, n.FsMtimeNs.Int64)
}

// contentVersion names a toolVersion opaquely, for the addons: what a job
// read (ProbeMedia, MediaPoster) and what PutAddonThumbnails compares.
func contentVersion(toolVersion string) string {
	sum := sha256.Sum256([]byte(toolVersion))
	return hex.EncodeToString(sum[:16])
}

// toolGrant is the grant of the current version of the file nodeID.
func (s *Server) toolGrant(ctx context.Context, nodeID string) (tools.Grant, error) {
	n, err := s.q.GetNode(ctx, nodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return tools.Grant{}, errors.Join(errNodeNotFound, ErrNoFile)
	}
	if err != nil {
		return tools.Grant{}, fmt.Errorf("get node %s: %w", nodeID, err)
	}
	if !liveFile(n) {
		return tools.Grant{}, errors.Join(errNodeNotFound, ErrNoFile)
	}
	return tools.Grant{Node: n.ID, Version: toolVersion(n), Size: n.Size}, nil
}

// ToolsAvailable reports whether the Tools service (or the local ffmpeg)
// can run jobs: what the Components page and the addons that need it read.
func (s *Server) ToolsAvailable(ctx context.Context) bool { return s.tools.Available(ctx) }

// ProbeMedia probes the current version of the file nodeID with ffprobe,
// through the Tools service, and returns the version it read (its job
// token's: PutAddonThumbnails compares it). No access is checked: it is for
// background work (the video previews addon).
func (s *Server) ProbeMedia(ctx context.Context, nodeID string) (tools.Probe, string, error) {
	g, err := s.toolGrant(ctx, nodeID)
	if err != nil {
		return tools.Probe{}, "", err
	}
	p, err := s.tools.Probe(ctx, g)
	if err != nil {
		return tools.Probe{}, "", err
	}
	return p, contentVersion(g.Version), nil
}

// MediaPoster returns a JPEG frame of the current version of the file
// nodeID, through the Tools service, and the version it read, as
// ProbeMedia. No access is checked, as ProbeMedia.
func (s *Server) MediaPoster(ctx context.Context, nodeID string, o tools.PosterOptions) ([]byte, string, error) {
	g, err := s.toolGrant(ctx, nodeID)
	if err != nil {
		return nil, "", err
	}
	img, err := s.tools.Poster(ctx, g, o)
	if err != nil {
		return nil, "", err
	}
	return img, contentVersion(g.Version), nil
}
