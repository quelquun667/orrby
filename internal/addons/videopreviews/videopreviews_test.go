package videopreviews

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

const alex addon.UserID = 1

var (
	t0    = time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	dbSeq atomic.Int64
)

func open(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:vp"+strconv.FormatInt(dbSeq.Add(1), 10)+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	return db
}

// fakeTools is the Tools service of the tests: every video of media has a
// duration and a picture size; posters are plain JPEGs of that size.
type fakeTools struct {
	h         *addontest.Host
	up        bool
	available int
	probes    int
	media     map[string]addon.Media
	probeErr  map[string]error
	posterAt  []float64
	widths    []int
	// posterData replaces the poster of a video with these bytes.
	posterData map[string][]byte
	// onProbe and onPoster run while a probe or a poster is taken (a file
	// that changes then).
	onProbe, onPoster func(nodeID string)
}

func (f *fakeTools) Available(context.Context) bool { f.available++; return f.up }

func (f *fakeTools) Probe(_ context.Context, id string) (addon.Media, error) {
	f.probes++
	if !f.up {
		return addon.Media{}, addon.ErrToolsUnavailable
	}
	m := f.media[id]
	m.Version = addontest.Version(f.h.Files[id]) // what ffprobe read
	if f.onProbe != nil {
		f.onProbe(id)
	}
	if err := f.probeErr[id]; err != nil {
		return addon.Media{}, err
	}
	return m, nil
}

func (f *fakeTools) Poster(_ context.Context, id string, at float64, width int) ([]byte, string, error) {
	if !f.up {
		return nil, "", addon.ErrToolsUnavailable
	}
	f.posterAt, f.widths = append(f.posterAt, at), append(f.widths, width)
	read := addontest.Version(f.h.Files[id]) // what ffmpeg read
	if f.onPoster != nil {
		f.onPoster(id)
	}
	if data, ok := f.posterData[id]; ok {
		return data, read, nil
	}
	m := f.media[id]
	w, h := m.Width, m.Height
	if w > width {
		w, h = width, h*width/w
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), read, nil
}

type env struct {
	t     *testing.T
	a     *Addon
	h     *addontest.Host
	tools *fakeTools
	seq   int64
}

// newEnv starts the addon with files already there (its first tick runs
// at Start, synchronously on the fake Host).
func newEnv(t *testing.T, up bool, files ...addon.Node) *env {
	t.Helper()
	ft := &fakeTools{up: up, media: map[string]addon.Media{}, probeErr: map[string]error{}}
	h := &addontest.Host{
		AddonID: ID, Database: open(t), Files: map[string]addon.Node{}, Clock: t0, Media: ft,
		Accounts: map[addon.UserID]addon.Account{alex: {ID: alex, Username: "alex"}}, CallerID: alex,
		Levels: map[addon.UserID]map[string]access.Level{alex: {}},
	}
	ft.h = h
	e := &env{t: t, a: New(), h: h, tools: ft}
	for _, n := range files {
		e.put(n)
	}
	if err := e.a.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	return e
}

// video is a video node of w×h pixels and d seconds, known to the fake.
func (e *env) video(id string, w, h int, d float64) addon.Node {
	e.tools.media[id] = addon.Media{Format: "mov,mp4", Duration: d, Width: w, Height: h}
	return addon.Node{ID: id, SpaceID: 1, Name: id + ".mp4", Size: 1000, MIME: "video/mp4", Modified: t0}
}

func (e *env) put(n addon.Node) {
	e.h.Files[n.ID] = n
	e.h.Levels[alex][n.ID] = access.Read
}

// change records n in the files and the feed.
func (e *env) change(n addon.Node, kind addon.ChangeKind) {
	if kind == addon.ChangeDeleted {
		delete(e.h.Files, n.ID)
	} else {
		e.put(n)
	}
	e.seq++
	e.h.Feed = append(e.h.Feed, addon.Change{Seq: e.seq, NodeID: n.ID, SpaceID: 1, Kind: kind, At: e.h.Clock})
}

func (e *env) tick()                 { e.a.tick(e.t.Context()) }
func (e *env) later(d time.Duration) { e.h.Clock = e.h.Clock.Add(d) }

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.h.Database.QueryRowContext(e.t.Context(), q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) jobs() int { return e.count(`SELECT count(*) FROM a_videopreviews_jobs`) }

// sizes returns the thumbnail sizes stored for a node, and the longest side
// of each.
func (e *env) sizes(id string) map[int]int {
	e.t.Helper()
	out := map[int]int{}
	for _, th := range e.h.Thumbnails(id) {
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(th.Data))
		if err != nil || th.MIME != "image/jpeg" {
			e.t.Fatalf("thumbnail %d of %s: %v, %s", th.Size, id, err, th.MIME)
		}
		out[th.Size] = max(cfg.Width, cfg.Height)
	}
	return out
}

func (e *env) media(id string) mediaJSON {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.a.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(e.t.Context(), http.MethodGet, "/media/"+id, nil))
	if rec.Code != http.StatusOK {
		return mediaJSON{State: "http " + strconv.Itoa(rec.Code)}
	}
	var out mediaJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func TestManifestIsValid(t *testing.T) {
	a := New()
	if err := addon.Validate(a.Manifest(), a.Migrations()); err != nil {
		t.Fatal(err)
	}
	if m := a.Manifest(); !m.NeedsTools || m.Idle.Tasks != 1 {
		t.Errorf("manifest = %+v, want NeedsTools and one idle task", m)
	}
}

// The first start queues the videos already there (and only videos); then
// the feed queues the new ones and the changed ones, and forgets the
// deleted ones.
func TestTheFeedFillsTheQueue(t *testing.T) {
	e := newEnv(t, false)
	old := e.video("old", 640, 360, 10)
	e2 := newEnv(t, false, old, addon.Node{ID: "txt", MIME: "text/plain", Size: 3, Modified: t0},
		addon.Node{ID: "dir", IsDir: true, Modified: t0})
	e2.tools.media = e.tools.media
	if n := e2.jobs(); n != 1 || e2.count(`SELECT count(*) FROM a_videopreviews_jobs WHERE node_id = 'old'`) != 1 {
		t.Fatalf("after the first start: %d jobs, want the old video only", n)
	}

	e = e2
	clip := e.video("clip", 640, 360, 10)
	e.change(clip, addon.ChangeCreated)
	e.change(addon.Node{ID: "notes.txt", MIME: "text/plain", Modified: t0}, addon.ChangeCreated)
	trashed := e.video("bin", 640, 360, 10)
	trashed.Trashed = true
	e.change(trashed, addon.ChangeCreated)
	e.tick()
	if n := e.jobs(); n != 2 {
		t.Fatalf("after the feed: %d jobs, want 2 (old, clip)", n)
	}
	if got := e.media("clip"); got.State != statePending || got.DurationSeconds != nil {
		t.Errorf("media of a queued clip = %+v", got)
	}

	// Tools comes up: both get posters, the queue empties.
	e.tools.up = true
	e.later(time.Hour)
	e.tick()
	if n := e.jobs(); n != 0 || len(e.h.Thumbnails("clip")) != 2 || len(e.h.Thumbnails("old")) != 2 {
		t.Fatalf("after the run: %d jobs, thumbnails %v %v", n, e.sizes("clip"), e.sizes("old"))
	}

	// A move or a trash queues nothing; the same content again neither.
	e.change(clip, addon.ChangeMoved)
	e.change(clip, addon.ChangeRestored)
	e.tools.up = false
	e.tick()
	if n := e.jobs(); n != 0 {
		t.Fatalf("a move and a restore of the same content queued %d jobs", n)
	}

	// Its content changes: queued again, its duration forgotten.
	clip.Size, clip.Modified = 2000, t0.Add(time.Minute)
	e.change(clip, addon.ChangeContent)
	e.tick()
	if n := e.jobs(); n != 1 || e.media("clip").State != statePending {
		t.Fatalf("a changed video: %d jobs, media %+v", n, e.media("clip"))
	}
	// Deleted for good: forgotten.
	e.change(clip, addon.ChangeDeleted)
	e.change(old, addon.ChangeDeleted)
	e.tick()
	if n := e.jobs() + e.count(`SELECT count(*) FROM a_videopreviews_media`); n != 0 {
		t.Fatalf("after the deletes: %d rows left", n)
	}
}

// The poster is taken at a tenth of the duration, at most 1024 pixels on
// its longest side; the 256 and 1024 thumbnails are stored, and the
// duration is served to a person who may view the file.
func TestPosterAndDuration(t *testing.T) {
	e := newEnv(t, true)
	wide := e.video("wide", 1920, 1080, 50)
	tall := e.video("tall", 1080, 1920, 8)
	tiny := e.video("tiny", 200, 100, 0)
	for _, n := range []addon.Node{wide, tall, tiny} {
		e.change(n, addon.ChangeCreated)
	}
	e.tick()
	if got := e.sizes("wide"); got[256] != 256 || got[1024] != 1024 || len(got) != 2 {
		t.Errorf("wide thumbnails = %v", got)
	}
	if got := e.sizes("tall"); got[256] != 256 || got[1024] != 1024 {
		t.Errorf("tall thumbnails = %v", got)
	}
	if got := e.sizes("tiny"); got[256] != 200 || len(got) != 1 {
		t.Errorf("tiny thumbnails = %v, want only the 256 one, 200 px", got)
	}
	// Order of the jobs: by node id among those due at once (tall, tiny, wide).
	if len(e.tools.posterAt) != 3 || e.tools.posterAt[2] != 5 || e.tools.posterAt[0] != 0.8 {
		t.Errorf("posters taken at %v, want a tenth of each duration", e.tools.posterAt)
	}
	if e.tools.widths[0] != 576 || e.tools.widths[2] != 1024 {
		t.Errorf("poster widths %v, want 576 for the portrait video, 1024 otherwise", e.tools.widths)
	}
	if got := e.media("wide"); got.State != stateReady || got.DurationSeconds == nil || *got.DurationSeconds != 50 {
		t.Errorf("media of wide = %+v", got)
	}
	if got := e.media("tiny"); got.State != stateReady || got.DurationSeconds != nil {
		t.Errorf("media of a video of unknown duration = %+v", got)
	}
	delete(e.h.Levels[alex], "wide")
	if got := e.media("wide"); got.State != "http 404" {
		t.Errorf("media of a video alex may not view = %+v, want 404", got)
	}
}

// While the Tools service is down nothing fails: the job waits, with a
// delay that grows, and runs once the service is back.
func TestToolsDownThenBack(t *testing.T) {
	e := newEnv(t, false)
	e.change(e.video("clip", 640, 360, 10), addon.ChangeCreated)
	e.tick()
	if e.jobs() != 1 || e.tools.probes != 0 || e.count(`SELECT attempts + failed FROM a_videopreviews_jobs`) != 0 {
		t.Fatalf("Tools down: %d jobs, %d probes", e.jobs(), e.tools.probes)
	}
	asked := e.tools.available
	e.later(20 * time.Second)
	e.tick()
	if e.tools.available != asked {
		t.Fatal("the service was asked again before the delay")
	}
	e.later(11 * time.Second) // 31 s: past the first delay (30 s)
	e.tick()
	if e.tools.available != asked+1 {
		t.Fatal("the service was not asked again after the delay")
	}
	e.later(45 * time.Second) // within the second delay (60 s)
	e.tick()
	if e.tools.available != asked+1 {
		t.Fatal("the delay did not grow")
	}

	// Available, but the service goes away during the job: still nothing
	// counted against the file.
	e.later(time.Hour)
	e.tools.up = true
	e.tools.probeErr["clip"] = addon.ErrToolsUnavailable
	e.tick()
	if e.jobs() != 1 || e.count(`SELECT attempts + failed FROM a_videopreviews_jobs`) != 0 {
		t.Fatal("a Tools service that went away was counted against the file")
	}

	delete(e.tools.probeErr, "clip")
	e.later(time.Hour)
	e.tick()
	if e.jobs() != 0 || len(e.h.Thumbnails("clip")) != 2 {
		t.Fatalf("Tools back: %d jobs, %d thumbnails", e.jobs(), len(e.h.Thumbnails("clip")))
	}
	if e.a.toolsDelay != 0 {
		t.Errorf("the delay is %v after a job ran, want 0", e.a.toolsDelay)
	}
}

// A video that changes while its poster is taken gets no stale poster; a
// file Tools cannot read is given up at once; another error is tried again
// later, three times at most.
func TestChangedUnreadableAndRetried(t *testing.T) {
	e := newEnv(t, true)
	clip := e.video("clip", 640, 360, 10)
	e.change(clip, addon.ChangeCreated)
	e.tools.onPoster = func(id string) {
		n := e.h.Files[id]
		n.Size++
		e.h.Files[id] = n
	}
	e.tick()
	if len(e.h.Thumbnails("clip")) != 0 || e.jobs() != 0 {
		t.Fatalf("a video changed meanwhile: %d thumbnails, %d jobs", len(e.h.Thumbnails("clip")), e.jobs())
	}
	e.tools.onPoster = nil
	e.change(e.h.Files["clip"], addon.ChangeContent)
	e.tick()
	if len(e.h.Thumbnails("clip")) != 2 {
		t.Fatal("the change in the feed did not make a new poster")
	}

	e.tools.probeErr["bad"] = addon.ErrUnreadable
	e.change(e.video("bad", 640, 360, 10), addon.ChangeCreated)
	e.tick()
	if e.media("bad").State != stateFailed || e.tools.probes != 3 {
		t.Fatalf("an unreadable file: media %+v after %d probes", e.media("bad"), e.tools.probes)
	}

	e.tools.probeErr["slow"] = errors.New("tools: timeout (504)")
	e.change(e.video("slow", 640, 360, 10), addon.ChangeCreated)
	e.tick()
	for i, wait := range []time.Duration{time.Minute, 2 * time.Minute} {
		if e.media("slow").State != statePending {
			t.Fatalf("after try %d: %+v", i+1, e.media("slow"))
		}
		e.later(wait - time.Second)
		before := e.tools.probes
		e.tick()
		if e.tools.probes != before {
			t.Fatalf("try %d ran before its delay", i+2)
		}
		e.later(time.Second)
		e.tick()
	}
	if e.media("slow").State != stateFailed || e.count(`SELECT attempts FROM a_videopreviews_jobs WHERE node_id = 'slow'`) != 3 {
		t.Fatalf("after three tries: %+v", e.media("slow"))
	}
	// Its content changes: tried again from the start.
	slow := e.h.Files["slow"]
	slow.Size++
	delete(e.tools.probeErr, "slow")
	e.change(slow, addon.ChangeContent)
	e.tick()
	if e.media("slow").State != stateReady {
		t.Fatalf("a failed video that changed: %+v", e.media("slow"))
	}
}

// A video that Orrby refused to the job (moved, or trashed and restored,
// while ffmpeg read it: its token no longer matched) is tried again later,
// the try not counted, and gets its poster with no change in the feed. One
// still in the trash is dropped; its restore queues it again.
func TestARefusedVideoIsTriedAgain(t *testing.T) {
	e := newEnv(t, true)
	refused := func(id string) error {
		return fmt.Errorf("node %s: the file was refused to the job or cut: %w", id, addon.ErrNotFound)
	}
	clip := e.video("clip", 640, 360, 10)
	e.change(clip, addon.ChangeCreated)
	e.tools.probeErr["clip"] = refused("clip")
	e.tools.onProbe = func(id string) {
		n := e.h.Files[id]
		n.ParentID = "elsewhere"
		e.change(n, addon.ChangeMoved)
	}
	e.tick()
	if e.jobs() != 1 || e.count(`SELECT attempts + failed FROM a_videopreviews_jobs WHERE node_id = 'clip'`) != 0 ||
		e.media("clip").State != statePending {
		t.Fatalf("a refused video: %d jobs, media %+v", e.jobs(), e.media("clip"))
	}
	e.tools.onProbe = nil
	delete(e.tools.probeErr, "clip")
	e.later(refusedDelay - time.Second)
	probes := e.tools.probes
	e.tick()
	if e.tools.probes != probes {
		t.Fatal("a refused video was tried again before the delay")
	}
	e.later(time.Second)
	e.tick()
	if e.media("clip").State != stateReady || len(e.h.Thumbnails("clip")) != 2 {
		t.Fatalf("a moved video: media %+v, %d thumbnails", e.media("clip"), len(e.h.Thumbnails("clip")))
	}

	bin := e.video("bin", 640, 360, 10)
	e.change(bin, addon.ChangeCreated)
	e.tools.probeErr["bin"] = refused("bin")
	e.tools.onProbe = func(id string) {
		n := e.h.Files[id]
		n.Trashed = true
		e.change(n, addon.ChangeTrashed)
	}
	e.tick()
	if e.jobs() != 0 {
		t.Fatalf("a video trashed while it was read: %d jobs, want 0", e.jobs())
	}
	e.tools.onProbe = nil
	delete(e.tools.probeErr, "bin")
	bin.Trashed = false
	e.change(bin, addon.ChangeRestored)
	e.tick()
	if e.media("bin").State != stateReady {
		t.Fatalf("a restored video: media %+v", e.media("bin"))
	}
}

// A poster made of a content that is no longer the file's is not kept: a
// video moved (in a mounted space) after ffmpeg read it, or between its
// probe and its poster, is tried again later and then gets its poster.
func TestAPosterOfAnotherContentIsNotKept(t *testing.T) {
	for name, moved := range map[string]func(*fakeTools, func(string)){
		"after the poster":                 func(f *fakeTools, fn func(string)) { f.onPoster = fn },
		"between the probe and the poster": func(f *fakeTools, fn func(string)) { f.onProbe = fn },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, true)
			e.change(e.video("clip", 640, 360, 10), addon.ChangeCreated)
			moved(e.tools, func(id string) {
				n := e.h.Files[id]
				n.ParentID = "elsewhere"
				e.change(n, addon.ChangeMoved)
			})
			e.tick()
			if len(e.h.Thumbnails("clip")) != 0 || e.media("clip").State != statePending ||
				e.count(`SELECT attempts + failed FROM a_videopreviews_jobs WHERE node_id = 'clip'`) != 0 {
				t.Fatalf("moved while it was read: %d thumbnails, media %+v", len(e.h.Thumbnails("clip")), e.media("clip"))
			}
			moved(e.tools, nil)
			e.later(refusedDelay)
			e.tick()
			if len(e.h.Thumbnails("clip")) != 2 || e.media("clip").State != stateReady {
				t.Fatalf("tried again: %d thumbnails, media %+v", len(e.h.Thumbnails("clip")), e.media("clip"))
			}
		})
	}
}

// A feed purged past the cursor (the addon removed for weeks, then added
// again) makes it look at every video again, and only the changed ones
// are queued.
func TestExpiredCursorRescans(t *testing.T) {
	e := newEnv(t, true)
	a, b := e.video("a", 640, 360, 10), e.video("b", 640, 360, 10)
	e.change(a, addon.ChangeCreated)
	e.change(b, addon.ChangeCreated)
	e.tick()
	probes := e.tools.probes
	b.Size = 5
	e.put(b)
	e.h.Feed, e.h.Oldest = nil, e.seq+50 // everything after the cursor was purged
	e.seq += 60
	e.h.Feed = []addon.Change{{Seq: e.seq, NodeID: "x", Kind: addon.ChangeMoved}}
	e.tick()
	if e.tools.probes != probes+1 || e.count(`SELECT count(*) FROM a_videopreviews_media WHERE node_id = 'b' AND version = ?`, version(b)) != 1 {
		t.Fatalf("after the rescan: %d probes (want one more, for b)", e.tools.probes-probes)
	}
	if e.count(`SELECT count(*) FROM a_videopreviews_state WHERE scan_after IS NULL AND cursor = ?`, e.seq) != 1 {
		t.Fatal("the rescan did not end, or the cursor did not move to the newest change")
	}
}

// A video whose content changes into something else (a file of a mounted
// space rewritten as a text file) is forgotten: Impact no longer counts it,
// and GET media/{id} no longer says it is ready.
func TestAVideoThatIsNoLongerOneIsForgotten(t *testing.T) {
	e := newEnv(t, true)
	clip := e.video("clip", 640, 360, 10)
	e.change(clip, addon.ChangeCreated)
	e.tick()
	if e.media("clip").State != stateReady {
		t.Fatalf("media of clip = %+v", e.media("clip"))
	}
	clip.MIME, clip.Size = "text/plain", 12
	e.change(clip, addon.ChangeContent)
	e.tick()
	counts, err := impact(t.Context(), e.h.Database)
	if err != nil || counts[0].N != 0 || e.media("clip").State != stateNone {
		t.Fatalf("after its content became text: impact %+v (%v), media %+v", counts, err, e.media("clip"))
	}
	if n := e.jobs() + e.count(`SELECT count(*) FROM a_videopreviews_media`); n != 0 {
		t.Errorf("%d rows left for a file that is no longer a video", n)
	}
}

// A file Orrby made thumbnails of itself is nothing to do: one try, no
// failure, no job left.
func TestAFileWithOrrbysThumbnailsIsNotAFailure(t *testing.T) {
	e := newEnv(t, true)
	e.h.CoreThumbnails = map[string]bool{"clip": true}
	e.change(e.video("clip", 640, 360, 10), addon.ChangeCreated)
	e.tick()
	e.later(time.Hour)
	e.tick()
	if e.tools.probes != 1 || e.jobs() != 0 || e.media("clip").State != stateNone {
		t.Fatalf("a file with Orrby's thumbnails: %d probes, %d jobs, media %+v", e.tools.probes, e.jobs(), e.media("clip"))
	}
}

// A new rescan of every video (a feed purged past the cursor) leaves a
// failed file failed: its content did not change, and it is not tried again.
func TestARescanKeepsFailedFilesFailed(t *testing.T) {
	e := newEnv(t, true)
	e.tools.probeErr["bad"] = addon.ErrUnreadable
	e.change(e.video("bad", 640, 360, 10), addon.ChangeCreated)
	e.tick()
	if e.media("bad").State != stateFailed {
		t.Fatalf("media of bad = %+v, want failed", e.media("bad"))
	}
	probes := e.tools.probes
	e.h.Feed, e.h.Oldest = nil, e.seq+50
	e.seq += 60
	e.h.Feed = []addon.Change{{Seq: e.seq, NodeID: "x", Kind: addon.ChangeMoved}}
	e.later(time.Hour)
	e.tick()
	if e.media("bad").State != stateFailed || e.tools.probes != probes ||
		e.count(`SELECT count(*) FROM a_videopreviews_state WHERE scan_after IS NULL AND cursor = ?`, e.seq) != 1 {
		t.Fatalf("after a rescan: media %+v, %d more probes", e.media("bad"), e.tools.probes-probes)
	}
}

// Impact counts the videos with posters.
func TestImpact(t *testing.T) {
	e := newEnv(t, true)
	e.change(e.video("clip", 640, 360, 10), addon.ChangeCreated)
	e.tick()
	counts, err := impact(t.Context(), e.h.Database)
	if err != nil || len(counts) != 1 || counts[0].N != 1 || counts[0].Key != "addon_videopreviews_impact_posters" {
		t.Fatalf("impact = %+v, %v", counts, err)
	}
}
