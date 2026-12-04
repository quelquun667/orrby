package update

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

type fakeSettings struct {
	mu sync.Mutex
	m  map[string]string
}

func (f *fakeSettings) GetSetting(_ context.Context, key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.m[key]
	if !ok {
		return "", sql.ErrNoRows
	}
	return v, nil
}

func (f *fakeSettings) SetSetting(_ context.Context, arg store.SetSettingParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.m[arg.Key] = arg.Value
	return nil
}

func (f *fakeSettings) set(key, value string) {
	_ = f.SetSetting(context.Background(), store.SetSettingParams{Key: key, Value: value})
}

func (f *fakeSettings) state(t *testing.T) State {
	t.Helper()
	_, st, err := Read(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// fakeClock hands each wait of the checker to the test, which fires it.
type fakeClock struct {
	mu    sync.Mutex
	now   time.Time
	waits chan fakeWait
}

type fakeWait struct {
	d    time.Duration
	fire chan time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *fakeClock) after(d time.Duration) (<-chan time.Time, func()) {
	w := fakeWait{d: d, fire: make(chan time.Time, 1)}
	c.waits <- w
	return w.fire, func() {}
}

// nextWait is the checker's next wait; it fails after 5 s.
func (c *fakeClock) nextWait(t *testing.T) fakeWait {
	t.Helper()
	select {
	case w := <-c.waits:
		return w
	case <-time.After(5 * time.Second):
		t.Fatal("the checker planned no wait")
		return fakeWait{}
	}
}

// noWait checks the checker plans nothing for a moment (switch off).
func (c *fakeClock) noWait(t *testing.T) {
	t.Helper()
	select {
	case w := <-c.waits:
		t.Fatalf("the checker planned a wait of %v; want none", w.d)
	case <-time.After(200 * time.Millisecond):
	}
}

type release struct {
	requests atomic.Int32
	mu       sync.Mutex
	headers  http.Header
	tag      string
}

func (r *release) handler(w http.ResponseWriter, req *http.Request) {
	r.requests.Add(1)
	r.mu.Lock()
	r.headers = req.Header.Clone()
	tag := r.tag
	r.mu.Unlock()
	_, _ = io.WriteString(w, `{"tag_name":"`+tag+`","html_url":"https://evil.example/","body":"x"}`)
}

func testChecker(t *testing.T, settings Settings, url string) (*Checker, *fakeClock) {
	t.Helper()
	clock := &fakeClock{now: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC), waits: make(chan fakeWait, 4)}
	c := newChecker(settings, slog.New(slog.DiscardHandler), url, http.DefaultTransport)
	c.now = clock.Now
	c.after = clock.after
	c.jitter = func(time.Duration) time.Duration { return 0 }
	return c, clock
}

func newSettings() *fakeSettings { return &fakeSettings{m: map[string]string{}} }

// attemptWith runs one request against handler and returns the kept state.
func attemptWith(t *testing.T, handler http.HandlerFunc, before State) (State, *Checker) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	settings := newSettings()
	c, _ := testChecker(t, settings, srv.URL+"/repos/quelquun667/orrby/releases/latest")
	c.timeout = 300 * time.Millisecond
	c.attempt(context.Background(), before)
	return settings.state(t), c
}

func TestAttemptSuccess(t *testing.T) {
	rel := &release{tag: "v1.2.0"}
	st, c := attemptWith(t, rel.handler, State{})
	if st.Latest != "1.2.0" || st.Error != "" || st.CheckedAt.IsZero() || !st.AttemptAt.Equal(st.CheckedAt) {
		t.Fatalf("state = %+v; want latest 1.2.0, checked now", st)
	}
	// Nothing else is sent: the two headers, no version, no identifier.
	h := rel.headers
	if h.Get("User-Agent") != "Orrby" || h.Get("Accept") != "application/vnd.github+json" {
		t.Errorf("headers = %v", h)
	}
	for name := range h {
		switch name {
		case "User-Agent", "Accept", "Accept-Encoding":
		default:
			t.Errorf("header %s sent; want only User-Agent and Accept", name)
		}
	}
	if c.url == LatestURL {
		t.Fatal("the test asked GitHub")
	}
}

func TestAttemptFailuresKeepTheLastRelease(t *testing.T) {
	before := State{Latest: "1.1.0", CheckedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		AttemptAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	other := httptest.NewServer(http.HandlerFunc((&release{tag: "v9.9.9"}).handler))
	t.Cleanup(other.Close)
	cases := []struct {
		name    string
		handler http.HandlerFunc
		code    string
		status  int
	}{
		{"500", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "boom", http.StatusInternalServerError) }, ErrStatus, 500},
		{"404 no release", func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) }, ErrStatus, 404},
		{"timeout", func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
		}, ErrTimeout, 0},
		{"body over 1 MiB", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"tag_name":"v1.2.0","body":"`+strings.Repeat("x", maxBody)+`"}`)
		}, ErrTooLarge, 0},
		{"tag_name not vX.Y.Z", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"tag_name":"1.2.0"}`)
		}, ErrInvalid, 0},
		{"tag_name a pre-release", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"tag_name":"v1.2.0-rc.1"}`)
		}, ErrInvalid, 0},
		{"tag_name missing", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"name":"v1.2.0"}`)
		}, ErrInvalid, 0},
		{"not JSON", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `<html>`) }, ErrInvalid, 0},
		{"redirect to another host", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+"/latest", http.StatusFound)
		}, ErrRedirect, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st, _ := attemptWith(t, c.handler, before)
			if st.Error != c.code || st.Status != c.status {
				t.Errorf("error = %q (status %d), want %q (%d)", st.Error, st.Status, c.code, c.status)
			}
			if st.Latest != "1.1.0" || !st.CheckedAt.Equal(before.CheckedAt) {
				t.Errorf("state = %+v; want the last release kept", st)
			}
			if st.AttemptAt.Equal(before.AttemptAt) {
				t.Error("the attempt was not noted")
			}
		})
	}
}

func TestRedirectOnTheSameHostIsFollowed(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, srv.URL+"/new", http.StatusMovedPermanently)
			return
		}
		_, _ = io.WriteString(w, `{"tag_name":"v1.3.0"}`)
	}))
	t.Cleanup(srv.Close)
	settings := newSettings()
	c, _ := testChecker(t, settings, srv.URL+"/old")
	c.attempt(context.Background(), State{})
	if st := settings.state(t); st.Latest != "1.3.0" {
		t.Fatalf("state = %+v; want 1.3.0 through the redirect", st)
	}
}

// The calendar, the switch turned off (no request at all) then back on (a
// request at once), on a fake clock.
func TestRunCalendarAndSwitch(t *testing.T) {
	rel := &release{tag: "v1.2.0"}
	srv := httptest.NewServer(http.HandlerFunc(rel.handler))
	t.Cleanup(srv.Close)
	settings := newSettings()
	c, clock := testChecker(t, settings, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	// About a minute after the start, then every day.
	w := clock.nextWait(t)
	if w.d != FirstDelay {
		t.Fatalf("first wait %v, want %v", w.d, FirstDelay)
	}
	if rel.requests.Load() != 0 {
		t.Fatal("a request before the first minute")
	}
	clock.advance(w.d)
	w.fire <- clock.Now()
	w = clock.nextWait(t)
	if w.d != Interval || rel.requests.Load() != 1 {
		t.Fatalf("after the first request: wait %v, %d requests; want %v, 1", w.d, rel.requests.Load(), Interval)
	}
	if st := settings.state(t); st.Latest != "1.2.0" {
		t.Fatalf("state = %+v", st)
	}

	// Off: the day passes, no request, and nothing is planned any more.
	settings.set(SettingEnabled, "false")
	clock.advance(w.d)
	w.fire <- clock.Now()
	clock.noWait(t)
	if n := rel.requests.Load(); n != 1 {
		t.Fatalf("%d requests with the switch off; want none more", n)
	}
	c.Wake() // saving "off" again changes nothing
	clock.noWait(t)

	// Back on: a request goes at once, and Checking says so until it is done.
	rel.mu.Lock()
	rel.tag = "v1.3.0"
	rel.mu.Unlock()
	settings.set(SettingEnabled, "true")
	c.Recheck()
	w = clock.nextWait(t)
	if w.d != Interval || rel.requests.Load() != 2 {
		t.Fatalf("after turning it back on: wait %v, %d requests; want %v, 2", w.d, rel.requests.Load(), Interval)
	}
	if c.Checking() {
		t.Error("still checking after the request")
	}
	if st := settings.state(t); st.Latest != "1.3.0" {
		t.Fatalf("state = %+v; want 1.3.0", st)
	}
}

// A restart neither asks again before its time nor waits for nothing.
func TestRunAfterARestartKeepsTheCalendar(t *testing.T) {
	rel := &release{tag: "v1.2.0"}
	srv := httptest.NewServer(http.HandlerFunc(rel.handler))
	t.Cleanup(srv.Close)
	settings := newSettings()
	c, clock := testChecker(t, settings, srv.URL)
	kept, _ := json.Marshal(State{Latest: "1.2.0", AttemptAt: clock.Now().Add(-2 * time.Hour), CheckedAt: clock.Now().Add(-2 * time.Hour)})
	settings.set(SettingState, string(kept))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	if w := clock.nextWait(t); w.d != 22*time.Hour {
		t.Fatalf("first wait after a restart %v, want 22h", w.d)
	}
	if rel.requests.Load() != 0 {
		t.Fatal("a restart asked again before its time")
	}
}

// A state dated a year later (the clock was ahead, then set right) does not
// stop the check: the first wait is at most the day, not a year.
func TestRunStateDatedInTheFuture(t *testing.T) {
	rel := &release{tag: "v1.2.0"}
	srv := httptest.NewServer(http.HandlerFunc(rel.handler))
	t.Cleanup(srv.Close)
	settings := newSettings()
	c, clock := testChecker(t, settings, srv.URL)
	future := clock.Now().AddDate(1, 0, 0)
	kept, _ := json.Marshal(State{Latest: "1.2.0", AttemptAt: future, CheckedAt: future})
	settings.set(SettingState, string(kept))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	if w := clock.nextWait(t); w.d > Interval {
		t.Fatalf("first wait with a state dated a year later %v, want %v at most", w.d, Interval)
	}
}

// The switch turned off while a request is in flight: its answer is not
// kept, and nothing more is planned.
func TestSwitchOffDuringARequestKeepsNothing(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			close(started)
		}
		<-release
		_, _ = io.WriteString(w, `{"tag_name":"v1.9.0"}`)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	settings := newSettings()
	c, clock := testChecker(t, settings, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	w := clock.nextWait(t)
	clock.advance(w.d)
	w.fire <- clock.Now()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no request")
	}
	// Off, while the request is waiting for its answer; then the answer comes.
	settings.set(SettingEnabled, "false")
	c.Wake()
	close(release)
	clock.noWait(t)
	if _, err := settings.GetSetting(context.Background(), SettingState); err == nil {
		t.Fatalf("state kept after the switch was turned off: %+v", settings.state(t))
	}
}

// hookSettings runs after, once, when the switch is read (and says what it
// said before after ran).
type hookSettings struct {
	*fakeSettings
	after func()
	once  sync.Once
}

func (h *hookSettings) GetSetting(ctx context.Context, key string) (string, error) {
	v, err := h.fakeSettings.GetSetting(ctx, key)
	if key == SettingEnabled {
		h.once.Do(func() {
			if h.after != nil {
				h.after()
			}
		})
	}
	return v, err
}

// The switch is turned back on just after the loop read it off: the request
// still goes at once, not after the first minute.
func TestRecheckDuringTheOffBranchIsKept(t *testing.T) {
	rel := &release{tag: "v1.2.0"}
	srv := httptest.NewServer(http.HandlerFunc(rel.handler))
	t.Cleanup(srv.Close)
	base := newSettings()
	base.set(SettingEnabled, "false")
	settings := &hookSettings{fakeSettings: base}
	c, clock := testChecker(t, settings, srv.URL)
	settings.after = func() {
		base.set(SettingEnabled, "true")
		c.Recheck()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	w := clock.nextWait(t)
	if w.d != Interval || rel.requests.Load() != 1 {
		t.Fatalf("after the Recheck: wait %v, %d requests; want %v, 1 (the request goes at once)", w.d, rel.requests.Load(), Interval)
	}
	if c.Checking() {
		t.Error("still checking after the request")
	}
}

// Off from the start: no request ever, nothing planned.
func TestRunOffFromTheStart(t *testing.T) {
	rel := &release{tag: "v1.2.0"}
	srv := httptest.NewServer(http.HandlerFunc(rel.handler))
	t.Cleanup(srv.Close)
	settings := newSettings()
	settings.set(SettingEnabled, "false")
	c, clock := testChecker(t, settings, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	clock.noWait(t)
	cancel()
	<-done
	if n := rel.requests.Load(); n != 0 {
		t.Fatalf("%d requests with the switch off", n)
	}
}

func TestReadDefaults(t *testing.T) {
	settings := newSettings()
	on, st, err := Read(context.Background(), settings)
	if err != nil || !on || st != (State{}) {
		t.Fatalf("Read of an empty table = %v, %+v, %v; want on, empty", on, st, err)
	}
	settings.set(SettingState, "{not json")
	if _, st, err := Read(context.Background(), settings); err != nil || st != (State{}) {
		t.Fatalf("Read of a broken state = %+v, %v; want empty", st, err)
	}
}
