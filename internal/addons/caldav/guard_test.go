package caldav

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

// ruleHost is the core's rule as caldav sees it (#78): CalendarSyncFor
// leaves out, for an account, the sources whose component is closed to it.
type ruleHost struct {
	*addontest.Host
	mu     sync.Mutex
	closed map[addon.UserID]map[addon.SyncKind]bool
	err    error
}

func (h *ruleHost) CalendarSyncFor(ctx context.Context, owner addon.UserID, kinds ...addon.SyncKind) ([]addon.SyncSource, error) {
	all, err := h.Host.CalendarSyncFor(ctx, owner, kinds...)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return nil, h.err
	}
	var out []addon.SyncSource
	for _, s := range all {
		if !h.closed[owner][s.SyncKind()] {
			out = append(out, s)
		}
	}
	return out, err
}

func (h *ruleHost) close(owner addon.UserID, kinds ...addon.SyncKind) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed[owner] = map[addon.SyncKind]bool{}
	for _, k := range kinds {
		h.closed[owner][k] = true
	}
}

func newRuleEnv(t *testing.T) (*env, *ruleHost) {
	t.Helper()
	ev, rem := addontest.NewSyncSource(addon.SyncEvents), addontest.NewSyncSource(addon.SyncReminders)
	log := &bytes.Buffer{}
	h := &addontest.Host{AddonID: ID, CallerID: alex, Log: log, Sources: []addon.SyncSource{ev, rem},
		Accounts: map[addon.UserID]addon.Account{
			alex:    {ID: alex, Username: "alex", Language: "en", ByToken: true},
			camille: {ID: camille, Username: "camille", Language: "fr", ByToken: true},
		}}
	rh := &ruleHost{Host: h, closed: map[addon.UserID]map[addon.SyncKind]bool{}}
	a := New()
	if err := a.Start(t.Context(), rh); err != nil {
		t.Fatal(err)
	}
	return &env{t: t, a: a, h: h, ev: ev, rem: rem, log: log}, rh
}

// sameDAVAnswer fails unless two answers are the same: status, body and
// headers but Date.
func sameDAVAnswer(t *testing.T, what string, closed, absent *httptest.ResponseRecorder) {
	t.Helper()
	ch, ah := closed.Header().Clone(), absent.Header().Clone()
	ch.Del("Date")
	ah.Del("Date")
	if closed.Code != absent.Code || closed.Body.String() != absent.Body.String() || fmt.Sprint(ch) != fmt.Sprint(ah) {
		t.Errorf("%s: closed %d %v %q, absent %d %v %q", what, closed.Code, ch, closed.Body.String(), absent.Code, ah, absent.Body.String())
	}
}

// What a device gets (#78, "CalDAV: what the device gets"), by real
// requests: caldav open, Calendar closed to the account: the calendar home
// lists the Reminders only, and the events' address answers as when the
// Calendar is not added; both closed, a home without a collection. Nothing
// is sent to delete, the data stays, and opened again the same ETag comes
// back. Another account, without a rule, sees both.
func TestClosedCollectionsLeaveTheCalendarHome(t *testing.T) {
	e, rh := newRuleEnv(t)
	etag := e.ev.Seed(alex, "a.ics", "a@x", []byte(event("a@x", "A")), time.Time{}, time.Time{})
	both := func(w *httptest.ResponseRecorder) {
		t.Helper()
		wantIn(t, w, http.StatusMultiStatus, "/calendars/7/events/", "/calendars/7/reminders/")
	}
	both(e.do("PROPFIND", "/calendars/7/", "", "Depth", "1"))

	rh.close(alex, addon.SyncEvents)
	home := e.do("PROPFIND", "/calendars/7/", "", "Depth", "1")
	wantIn(t, home, http.StatusMultiStatus, "/calendars/7/reminders/")
	if strings.Contains(home.Body.String(), "/events/") {
		t.Errorf("the closed Calendar is still listed: %s", home.Body.String())
	}
	type req struct{ method, path, body string }
	reqs := []req{
		{"PROPFIND", ev, ""}, {"PROPFIND", ev + "a.ics", ""}, {"REPORT", ev, `<C:calendar-query xmlns:C="urn:ietf:params:xml:ns:caldav"/>`},
		{"GET", ev + "a.ics", ""}, {"PUT", ev + "b.ics", event("b@x", "B")}, {"DELETE", ev + "a.ics", ""},
	}
	var closed []*httptest.ResponseRecorder
	for _, r := range reqs {
		w := e.do(r.method, r.path, r.body, "Depth", "1")
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s, closed: %d %s", r.method, r.path, w.Code, w.Body.String())
		}
		closed = append(closed, w)
	}
	// The same requests with the Calendar not added at all (1.6.0).
	rh.close(alex)
	e.h.Sources = []addon.SyncSource{e.rem}
	for i, r := range reqs {
		sameDAVAnswer(t, r.method+" "+r.path, closed[i], e.do(r.method, r.path, r.body, "Depth", "1"))
	}
	e.h.Sources = []addon.SyncSource{e.ev, e.rem}

	rh.close(alex, addon.SyncEvents, addon.SyncReminders)
	home = e.do("PROPFIND", "/calendars/7/", "", "Depth", "1")
	wantIn(t, home, http.StatusMultiStatus, "/calendars/7/")
	if b := home.Body.String(); strings.Contains(b, "/events/") || strings.Contains(b, "/reminders/") {
		t.Errorf("both closed: a collection is listed: %s", b)
	}
	// camille, no rule closes anything to her (as after the update).
	e.h.CallerID = camille
	both8 := e.do("PROPFIND", "/calendars/8/", "", "Depth", "1")
	wantIn(t, both8, http.StatusMultiStatus, "/calendars/8/events/", "/calendars/8/reminders/")
	e.h.CallerID = alex

	// Opened again: the event is there, with the same ETag; nothing was
	// deleted.
	rh.close(alex)
	got := e.do("GET", ev+"a.ics", "")
	if got.Code != http.StatusOK || got.Header().Get("ETag") != etag {
		t.Errorf("opened again: %d, ETag %q, want 200 and %q", got.Code, got.Header().Get("ETag"), etag)
	}

	// A read error of the rule: 500, never every collection.
	rh.mu.Lock()
	rh.err = errors.New("disk on fire")
	rh.mu.Unlock()
	wantErr(t, e.do("PROPFIND", "/calendars/7/", "", "Depth", "1"), http.StatusInternalServerError, "caldav_internal", "")
	wantErr(t, e.do("GET", ev+"a.ics", ""), http.StatusInternalServerError, "caldav_internal", "")
}
