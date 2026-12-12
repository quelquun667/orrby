package caldav

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addons/calendar"
	"github.com/quelquun667/orrby/internal/addons/reminders"
)

// propFilters is n prop-filters on DESCRIPTION, inside a VEVENT comp-filter.
func propFilters(n int, text string) string {
	return `<C:comp-filter name="VEVENT">` + strings.Repeat(`<C:prop-filter name="DESCRIPTION"><C:text-match>`+text+`</C:text-match></C:prop-filter>`, n) + `</C:comp-filter>`
}

// The prop-filters of a calendar-query are bounded: 16 of them, and a
// text-match of 1 KiB.
func TestQueryPropFilterBounds(t *testing.T) {
	e := newEnv(t)
	wantIn(t, e.do("REPORT", ev, query(propFilters(maxPropFilters, "x"))), http.StatusMultiStatus)
	wantErr(t, e.do("REPORT", ev, query(propFilters(maxPropFilters+1, "x"))), http.StatusForbidden,
		"caldav_unsupported_filter", "supported-filter")
	wantIn(t, e.do("REPORT", ev, query(propFilters(1, strings.Repeat("a", maxTextMatch)))), http.StatusMultiStatus)
	wantErr(t, e.do("REPORT", ev, query(propFilters(1, strings.Repeat("a", maxTextMatch+1)))), http.StatusForbidden,
		"caldav_unsupported_filter", "supported-filter")
	// A caseless text-match still finds its text, folded once.
	e.ev.Seed(alex, "a.ics", "a@x", []byte(event("a@x", "Dentist")), time.Time{}, time.Time{})
	q := `<C:comp-filter name="VEVENT"><C:prop-filter name="SUMMARY"><C:text-match>DENT</C:text-match></C:prop-filter></C:comp-filter>`
	wantIn(t, e.do("REPORT", ev, query(q)), http.StatusMultiStatus, ev+"a.ics")
}

// cancelling cancels the request at its first candidate, as a client that
// goes away does.
type cancelling struct {
	*addontest.SyncSource
	cancel context.CancelFunc
}

func (c cancelling) Query(ctx context.Context, owner addon.UserID, key string, q addon.SyncQuery, withData bool, fn func(addon.SyncItem) error) error {
	return c.SyncSource.Query(ctx, owner, key, q, withData, func(it addon.SyncItem) error {
		c.cancel()
		return fn(it)
	})
}

// With prop-filters, ctx is looked at for each candidate, not every 256.
func TestQueryLooksAtTheContextAtEachCandidate(t *testing.T) {
	e := newEnv(t)
	e.ev.Seed(alex, "a.ics", "a@x", []byte(event("a@x", "Dentist")), time.Time{}, time.Time{})
	ctx, cancel := context.WithCancel(t.Context())
	e.h.Sources = []addon.SyncSource{cancelling{e.ev, cancel}, e.rem}
	q := `<C:comp-filter name="VEVENT"><C:prop-filter name="SUMMARY"><C:text-match>dent</C:text-match></C:prop-filter></C:comp-filter>`
	r := httptest.NewRequestWithContext(ctx, "REPORT", ev, strings.NewReader(query(q)))
	w := httptest.NewRecorder()
	e.a.Handler().ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), "a.ics") {
		t.Fatalf("a candidate answered after the client went away: %d %s", w.Code, w.Body.String())
	}
	// matches itself stops on a dead context.
	res, err := calobj.Parse(t.Context(), []byte(event("b@x", "B")), string(addon.SyncEvents))
	if err != nil {
		t.Fatal(err)
	}
	plan := queryPlan{props: []propFilter{{name: "SUMMARY"}}}
	if ok, err := plan.matches(ctx, res); ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("matches on a dead context: %v %v", ok, err)
	}
}

// blocking holds each Items until release is closed, after saying so.
type blocking struct {
	*addontest.SyncSource
	in      chan struct{}
	release chan struct{}
}

func (b blocking) Items(ctx context.Context, owner addon.UserID, key string, withData bool, fn func(addon.SyncItem) error) error {
	b.in <- struct{}{}
	<-b.release
	return b.SyncSource.Items(ctx, owner, key, withData, fn)
}

// An account runs two heavy requests at once; the third waits for a slot,
// then passes, or gets 503 with Retry-After after heavyWait. A light one
// and another account's are not held.
func TestHeavyRequestsPerAccount(t *testing.T) {
	for _, wait := range []time.Duration{10 * time.Second, 50 * time.Millisecond} {
		t.Run(wait.String(), func(t *testing.T) {
			old := heavyWait
			heavyWait = wait
			t.Cleanup(func() { heavyWait = old })
			e := newEnv(t)
			b := blocking{e.ev, make(chan struct{}, 4), make(chan struct{})}
			e.h.Sources = []addon.SyncSource{b, e.rem}
			done := make(chan int, 2)
			for range 2 {
				go func() { done <- e.do("PROPFIND", ev, "", "Depth", "1").Code }()
				<-b.in
			}
			wantIn(t, e.do("PROPFIND", ev, "", "Depth", "0"), http.StatusMultiStatus)
			e.h.CallerID = camille
			wantIn(t, e.do("PROPFIND", "/calendars/8/reminders/", "", "Depth", "1"), http.StatusMultiStatus)
			e.h.CallerID = alex
			third := make(chan *httptest.ResponseRecorder, 1)
			go func() { third <- e.do("REPORT", "/calendars/7/reminders/", syncReport("")) }()
			select {
			case w := <-third:
				if wait > time.Second {
					t.Fatalf("the third did not wait: %d", w.Code)
				}
				wantErr(t, w, http.StatusServiceUnavailable, "caldav_busy", "")
				if got := w.Header().Get("Retry-After"); got != "5" {
					t.Fatalf("Retry-After %q", got)
				}
			case <-time.After(300 * time.Millisecond):
				if wait < time.Second {
					t.Fatal("no 503 after heavyWait")
				}
				close(b.release)
				wantIn(t, <-third, http.StatusMultiStatus, "<D:sync-token>")
			}
			if wait < time.Second {
				close(b.release)
			}
			for range 2 {
				if c := <-done; c != http.StatusMultiStatus {
					t.Fatalf("a held request: %d", c)
				}
			}
			e.a.slotsMu.Lock()
			defer e.a.slotsMu.Unlock()
			if len(e.a.slots) != 0 {
				t.Fatalf("slots left: %v", e.a.slots)
			}
		})
	}
}

// A D:prop names 200 properties at most.
func TestPropLimit(t *testing.T) {
	e := newEnv(t)
	props := func(n int) string { return strings.Repeat("<D:x/>", n) }
	wantIn(t, e.do("PROPFIND", ev, propfindOf(props(maxProps)), "Depth", "0"), http.StatusMultiStatus)
	wantErr(t, e.do("PROPFIND", ev, propfindOf(props(maxProps+1)), "Depth", "0"), http.StatusBadRequest, "caldav_xml_too_complex", "")
	sync := xmlDcl + `<D:sync-collection xmlns:D="DAV:"><D:sync-token/><D:sync-level>1</D:sync-level><D:prop>` + props(maxProps+1) + `</D:prop></D:sync-collection>`
	wantErr(t, e.do("REPORT", ev, sync), http.StatusBadRequest, "caldav_xml_too_complex", "")
	inc := xmlDcl + `<D:propfind xmlns:D="DAV:"><D:allprop/><D:include>` + props(maxProps+1) + `</D:include></D:propfind>`
	wantErr(t, e.do("PROPFIND", ev, inc, "Depth", "0"), http.StatusBadRequest, "caldav_xml_too_complex", "")
}

// brokenWriter fails every write of the body, as a connection gone does.
type brokenWriter struct{ *httptest.ResponseRecorder }

func (b brokenWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// counting counts the items a source sends.
type counting struct {
	*addontest.SyncSource
	n *atomic.Int64
}

func (c counting) Items(ctx context.Context, owner addon.UserID, key string, withData bool, fn func(addon.SyncItem) error) error {
	return c.SyncSource.Items(ctx, owner, key, withData, func(it addon.SyncItem) error {
		c.n.Add(1)
		return fn(it)
	})
}

// The answer stops at the first error of the connection.
func TestAnswerStopsAtTheFirstWriteError(t *testing.T) {
	e := newEnv(t)
	for i := range 200 {
		name := fmt.Sprintf("e%03d.ics", i)
		e.ev.Seed(alex, name, name, []byte(event(name, strings.Repeat("y", 1000))), time.Time{}, time.Time{})
	}
	n := &atomic.Int64{}
	e.h.Sources = []addon.SyncSource{counting{e.ev, n}, e.rem}
	func() {
		defer func() {
			if r := recover(); r != http.ErrAbortHandler { //nolint:errorlint // a sentinel compared as net/http does
				t.Fatalf("recovered %v, want http.ErrAbortHandler", r)
			}
		}()
		r := httptest.NewRequestWithContext(t.Context(), "PROPFIND", ev, strings.NewReader(propfindOf(`<D:getetag/><C:calendar-data/>`)))
		r.Header.Set("Depth", "1")
		e.a.Handler().ServeHTTP(brokenWriter{httptest.NewRecorder()}, r)
	}()
	if got := n.Load(); got >= 200 {
		t.Fatalf("%d items generated for a connection gone", got)
	}
}

// slow sends its items with a pause before each, as a slow link does.
type slow struct{ *addontest.SyncSource }

func (s slow) Items(ctx context.Context, owner addon.UserID, key string, withData bool, fn func(addon.SyncItem) error) error {
	return s.SyncSource.Items(ctx, owner, key, withData, func(it addon.SyncItem) error {
		time.Sleep(60 * time.Millisecond)
		return fn(it)
	})
}

// An answer that streams pushes its write deadline as it goes: it lasts
// longer than the server's WriteTimeout, and arrives whole.
func TestStreamPushesTheWriteDeadline(t *testing.T) {
	old := writeGrace
	writeGrace = 400 * time.Millisecond
	t.Cleanup(func() { writeGrace = old })
	e := newEnv(t)
	big := strings.Repeat("z", 1100<<10)
	for i := range 10 {
		name := fmt.Sprintf("b%d.ics", i)
		e.ev.Seed(alex, name, name, []byte(event(name, big)), time.Time{}, time.Time{})
	}
	e.h.Sources = []addon.SyncSource{slow{e.ev}, e.rem}
	srv := httptest.NewUnstartedServer(e.a.Handler())
	srv.Config.WriteTimeout = 400 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)
	r, err := http.NewRequestWithContext(t.Context(), "PROPFIND", srv.URL+ev, strings.NewReader(propfindOf(`<C:calendar-data/>`)))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Depth", "1")
	start := time.Now()
	res, err := srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil || !strings.HasSuffix(string(body), "</D:multistatus>") || strings.Count(string(body), "<D:response>") != 11 {
		t.Fatalf("after %v: %v, %d bytes, cut", time.Since(start), err, len(body))
	}
	if time.Since(start) < srv.Config.WriteTimeout {
		t.Fatalf("the answer took %v: the test proves nothing", time.Since(start))
	}
}

// failingGet answers err to Get and Items.
type failingGet struct {
	*addontest.SyncSource
	err error
}

func (f failingGet) Get(context.Context, addon.UserID, string, []string, bool, func(addon.SyncItem) error) error {
	return f.err
}

func (f failingGet) Items(context.Context, addon.UserID, string, bool, func(addon.SyncItem) error) error {
	return fmt.Errorf("list: %w", f.err)
}

// The Calendar removed during a request: 503 caldav_stopped, or a cut
// answer, and no line in the log.
func TestSourceStoppedDuringARequest(t *testing.T) {
	e := newEnv(t)
	e.h.Sources = []addon.SyncSource{failingGet{e.ev, addon.ErrStopped}, e.rem}
	wantErr(t, e.do(http.MethodGet, ev+"a.ics", ""), http.StatusServiceUnavailable, "caldav_stopped", "")
	func() {
		defer func() {
			if r := recover(); r != http.ErrAbortHandler { //nolint:errorlint // a sentinel compared as net/http does
				t.Fatalf("recovered %v, want http.ErrAbortHandler", r)
			}
		}()
		e.do("PROPFIND", ev, "", "Depth", "1")
	}()
	if e.log.Len() != 0 {
		t.Fatalf("logged: %s", e.log.String())
	}
}

// A method the addon does not serve is 405 with Allow on every address of
// one's own, a collection that does not exist included (where Apple and
// Thunderbird send MKCALENDAR).
func TestRefusedMethodsOnANewCollection(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/calendars/7/new-calendar/", "/calendars/7/events/a/b/", "/nothing"} {
		for _, m := range []string{"MKCALENDAR", "MKCOL", "MOVE", "COPY", "LOCK", "UNLOCK", "ACL", "POST"} {
			w := e.do(m, p, "")
			wantErr(t, w, http.StatusMethodNotAllowed, "caldav_method_not_allowed", "")
			if w.Header().Get("Allow") != allowed {
				t.Fatalf("%s %s: Allow %q", m, p, w.Header().Get("Allow"))
			}
		}
	}
	wantErr(t, e.do("PROPFIND", "/calendars/7/new-calendar/", ""), http.StatusNotFound, "caldav_not_found", "")
}

// A multiget's href of another person's collection is one 404, never an
// item of the caller's with the same name.
func TestMultigetKeepsToTheOwner(t *testing.T) {
	e := newEnv(t)
	e.ev.Seed(alex, "a.ics", "a@x", []byte(event("a@x", "Mine")), time.Time{}, time.Time{})
	other := prefix + "/calendars/8/events/a.ics"
	body := e.do("REPORT", ev, multiget(other)).Body.String()
	if strings.Count(body, "<D:response>") != 1 || !strings.Contains(body, other+"</D:href><D:status>HTTP/1.1 404") ||
		strings.Contains(body, "Mine") {
		t.Fatalf("multiget of another's href: %s", body)
	}
}

// endless is a body that does not end before 8 MiB (a guard for the test
// itself), and counts what is read of it.
type endless struct{ n *atomic.Int64 }

func (e endless) Read(p []byte) (int, error) {
	if e.n.Load() >= 8<<20 {
		return 0, io.EOF
	}
	e.n.Add(int64(len(p)))
	return len(p), nil
}

// A PUT reads MaxResource+1 bytes of a body that never ends, then 413.
func TestPutReadsNoMoreThanItsLimit(t *testing.T) {
	e := newEnv(t)
	n := &atomic.Int64{}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPut, ev+"a.ics", endless{n})
	w := httptest.NewRecorder()
	e.a.Handler().ServeHTTP(w, r)
	wantErr(t, w, http.StatusRequestEntityTooLarge, "caldav_resource_too_large", "")
	if got := n.Load(); got > calobj.MaxResource+1 {
		t.Fatalf("read %d bytes, want %d at most", got, calobj.MaxResource+1)
	}
}

// brokenBody fails after a few bytes, as a malformed chunked body does.
type brokenBody struct{ sent bool }

func (b *brokenBody) Read(p []byte) (int, error) {
	if b.sent {
		return 0, errors.New("malformed chunked encoding")
	}
	b.sent = true
	return copy(p, "BEGIN:VCAL"), nil
}

// A PUT whose body cannot be read is 400, not an empty 200.
func TestPutUnreadableBody(t *testing.T) {
	e := newEnv(t)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPut, ev+"a.ics", &brokenBody{})
	w := httptest.NewRecorder()
	e.a.Handler().ServeHTTP(w, r)
	wantErr(t, w, http.StatusBadRequest, "caldav_unreadable_body", "")
}

// realEnv is newEnv with the real Calendar and Reminders as sources.
func realEnv(t *testing.T, name string) *env {
	t.Helper()
	cal, rem := calendar.New(), reminders.New()
	db, err := sql.Open("sqlite", "file:"+name+"?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL);
		INSERT INTO users (id, username) VALUES (7, 'alex'), (8, 'camille')`); err != nil {
		t.Fatal(err)
	}
	accounts := map[addon.UserID]addon.Account{alex: {ID: alex, Username: "alex", Language: "en", ByToken: true}}
	for _, a := range []addon.Addon{cal, rem} {
		migrate(t, db, a.Manifest().ID, a.Migrations())
		if err := a.Start(t.Context(), &addontest.Host{AddonID: a.Manifest().ID, Database: db, CallerID: alex, Accounts: accounts}); err != nil {
			t.Fatal(err)
		}
	}
	e := newEnv(t)
	e.h.Sources = []addon.SyncSource{cal, rem}
	return e
}

// vdirsyncer lists a collection by a calendar-query of its component,
// without a time-range nor a UID: every item answers, in both collections
// (an empty answer made it delete everything on the device).
func TestQueryWithoutRangeListsEverything(t *testing.T) {
	e := realEnv(t, "caldav-rev160-query")
	for _, n := range []string{"one", "two"} {
		wantIn(t, e.do(http.MethodPut, ev+n+".ics", event(n+"@x", n)), http.StatusCreated)
		wantIn(t, e.do(http.MethodPut, "/calendars/7/reminders/"+n+".ics", todo(n+"@x")), http.StatusCreated)
	}
	for coll, comp := range map[string]string{ev: "VEVENT", "/calendars/7/reminders/": "VTODO"} {
		w := e.do("REPORT", coll, query(`<C:comp-filter name="`+comp+`"/>`), "Depth", "1")
		wantIn(t, w, http.StatusMultiStatus, coll+"one.ics", coll+"two.ics")
		if got := strings.Count(w.Body.String(), "<D:response>"); got != 2 {
			t.Fatalf("%s: %d responses, want 2: %s", comp, got, w.Body.String())
		}
		// By its UID, still one.
		w = e.do("REPORT", coll, query(`<C:comp-filter name="`+comp+`"><C:prop-filter name="UID"><C:text-match collation="i;octet">two@x</C:text-match></C:prop-filter></C:comp-filter>`))
		if got := strings.Count(w.Body.String(), "<D:response>"); got != 1 || !strings.Contains(w.Body.String(), coll+"two.ics") {
			t.Fatalf("%s by UID: %s", comp, w.Body.String())
		}
	}
}
