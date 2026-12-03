// Package videopreviews is the Video previews addon: a poster (a thumbnail
// taken at a tenth of the video) and the duration of every video, made by
// the Tools service (ffmpeg).
//
// It follows the core's change feed (Host.Changes) for the videos that are
// new or changed, in managed and mounted spaces alike, and queues them in
// a_videopreviews_jobs. Each job runs in a heavy-job slot: a probe gives the
// duration and the picture size, a poster is taken at 10 % of the duration,
// and the 256 and 1024 thumbnails are stored by the Host, marked as made by
// the addon, so the grid and the viewer show them. While the Tools service
// is down the jobs wait, with a delay that grows, and nothing fails.
//
// Removed with its data kept, the posters stay; a video whose content
// changes meanwhile loses its poster (a core trigger) and gets a new one
// once the addon is added again. Erased, its tables and the posters it made
// go, and only those.
package videopreviews

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

// ID is the addon's id: its route is under /api/v1/addons/videopreviews/
// and its tables are a_videopreviews_*.
const ID = "videopreviews"

//go:embed migrations/*.sql
var migrations embed.FS

// Addon is the Video previews addon.
type Addon struct {
	mu   sync.Mutex
	host addon.Host
	// toolsDelay is the wait after the Tools service was last found
	// unavailable (0 once it answers); toolsRetry is when to try again.
	toolsDelay time.Duration
	toolsRetry time.Time
}

// New returns a Video previews addon, not started.
func New() *Addon { return &Addon{} }

var (
	_ addon.Addon  = (*Addon)(nil)
	_ addon.Router = (*Addon)(nil)
)

// Manifest describes the addon. While idle it runs one task, which reads
// the change feed every ten seconds.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_videopreviews_name",
		DescriptionKey: "addon_videopreviews_description",
		Version:        "0.1.0",
		Tables: []addon.Table{
			{Name: "a_videopreviews_state"},
			{Name: "a_videopreviews_jobs"},
			{Name: "a_videopreviews_media"},
		},
		Idle:       addon.IdleCost{MemoryBytes: 1 << 20, Tasks: 1},
		NeedsTools: true,
		Impact:     impact,
	}
}

// impact counts the videos that have posters: erasing removes them.
func impact(ctx context.Context, q addon.Querier) ([]addon.Count, error) {
	var n int64
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_videopreviews_media WHERE posters > 0`).Scan(&n); err != nil {
		return nil, err
	}
	return []addon.Count{{Key: "addon_videopreviews_impact_posters", N: n}}, nil
}

// Migrations returns the addon's goose files.
func (a *Addon) Migrations() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the embed pattern above guarantees the directory
	}
	return sub
}

// Start keeps the Host and starts the task that follows the feed and runs
// the queue.
func (a *Addon) Start(_ context.Context, h addon.Host) error {
	a.mu.Lock()
	a.host, a.toolsDelay, a.toolsRetry = h, 0, time.Time{}
	a.mu.Unlock()
	h.Every("queue", time.Second, tickInterval, a.tick)
	return nil
}

// Stop forgets the Host; the core has stopped the task already.
func (a *Addon) Stop(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host = nil
	return nil
}

func (a *Addon) h() (addon.Host, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.host == nil {
		return nil, addon.ErrStopped
	}
	return a.host, nil
}

// Media states of GET media/{id}.
const (
	stateNone    = "none"    // not a video the addon knows
	statePending = "pending" // queued, or waiting for the Tools service
	stateReady   = "ready"   // posters stored
	stateFailed  = "failed"  // given up until the content changes
)

// mediaJSON is the answer of GET media/{id}: what the details panel shows.
type mediaJSON struct {
	State string `json:"state"`
	// DurationSeconds is null when unknown.
	DurationSeconds *float64 `json:"durationSeconds"`
}

// Handler serves GET media/{id}: the state and duration of a video the
// caller may view; 404 for anything else, as for a file they cannot see.
func (a *Addon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /media/{id}", a.serveMedia)
	return mux
}

func (a *Addon) serveMedia(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h, err := a.h()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Video previews are stopping.")
		return
	}
	caller, ok := h.Caller(ctx)
	id := r.PathValue("id")
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "No such file.")
		return
	}
	can, err := h.Can(ctx, caller.ID, id, access.View)
	if err != nil {
		h.Logger().ErrorContext(ctx, "video previews: check access", "error", err.Error())
		writeError(w, http.StatusInternalServerError, "internal", "Something went wrong.")
		return
	}
	if !can {
		writeError(w, http.StatusNotFound, "not_found", "No such file.")
		return
	}
	out, err := mediaState(ctx, h.DB(), id)
	if err != nil {
		h.Logger().ErrorContext(ctx, "video previews: read a video", "error", err.Error())
		writeError(w, http.StatusInternalServerError, "internal", "Something went wrong.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	type detail struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	writeJSON(w, status, struct {
		Error detail `json:"error"`
	}{detail{code, message}})
}
