package caldav

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

const (
	alex    addon.UserID = 7
	camille addon.UserID = 8
)

type env struct {
	t       *testing.T
	a       *Addon
	h       *addontest.Host
	ev, rem *addontest.SyncSource
	log     *bytes.Buffer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ev, rem := addontest.NewSyncSource(addon.SyncEvents), addontest.NewSyncSource(addon.SyncReminders)
	log := &bytes.Buffer{}
	h := &addontest.Host{AddonID: ID, CallerID: alex, Log: log, Sources: []addon.SyncSource{ev, rem},
		Accounts: map[addon.UserID]addon.Account{
			alex:    {ID: alex, Username: "alex", Language: "en", ByToken: true},
			camille: {ID: camille, Username: "camille", Language: "fr", ByToken: true},
		}}
	a := New()
	if err := a.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	return &env{t: t, a: a, h: h, ev: ev, rem: rem, log: log}
}

// do serves one request; hdr is pairs of a header and its value.
func (e *env) do(method, p, body string, hdr ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequestWithContext(e.t.Context(), method, p, strings.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.a.Handler().ServeHTTP(w, r)
	return w
}

// wantErr checks a refusal: its status, its code and its precondition.
func wantErr(t *testing.T, w *httptest.ResponseRecorder, status int, code, element string) {
	t.Helper()
	body := w.Body.String()
	if w.Code != status || !strings.Contains(body, "<O:code>"+code+"</O:code>") {
		t.Fatalf("got %d %s, want %d %s", w.Code, body, status, code)
	}
	if element != "" && !strings.Contains(body, ":"+element) {
		t.Fatalf("no precondition %s in %s", element, body)
	}
}

func wantIn(t *testing.T, w *httptest.ResponseRecorder, status int, parts ...string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("got %d %s, want %d", w.Code, w.Body.String(), status)
	}
	for _, p := range parts {
		if !strings.Contains(w.Body.String(), p) {
			t.Fatalf("%q missing from %s", p, w.Body.String())
		}
	}
}

func event(uid, summary string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\nBEGIN:VEVENT\r\nUID:" + uid +
		"\r\nDTSTAMP:20261206T120000Z\r\nDTSTART:20261210T090000Z\r\nDTEND:20261210T100000Z\r\nSUMMARY:" + summary +
		"\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
}

func todo(uid string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\nBEGIN:VTODO\r\nUID:" + uid +
		"\r\nDTSTAMP:20261206T120000Z\r\nSUMMARY:Call\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
}

const (
	ev     = "/calendars/7/events/"
	xmlDcl = `<?xml version="1.0" encoding="utf-8"?>`
)

func propfindOf(props string) string {
	return xmlDcl + `<D:propfind xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:A="http://apple.com/ns/ical/" xmlns:CS="http://calendarserver.org/ns/"><D:prop>` + props + `</D:prop></D:propfind>`
}

func TestManifest(t *testing.T) {
	m := New().Manifest()
	if err := addon.Validate(m, New().Migrations()); err != nil {
		t.Fatal(err)
	}
	if !addon.CalendarSyncAllowed(m.ID, m) || !slices.Equal(m.RequiresAny, []string{"calendar", "reminders"}) || len(m.Tables) != 0 {
		t.Fatalf("manifest %+v", m)
	}
}

func TestParsePath(t *testing.T) {
	for p, want := range map[string]target{
		"":                            {kind: targetRoot},
		"/":                           {kind: targetRoot},
		"/principals/7/":              {kind: targetPrincipal, owner: 7},
		"/principals/7":               {kind: targetPrincipal, owner: 7},
		"/calendars/7/":               {kind: targetHome, owner: 7},
		"/calendars/7/events":         {kind: targetCollection, owner: 7, key: "events"},
		"/calendars/7/reminders/":     {kind: targetCollection, owner: 7, key: "reminders"},
		"/calendars/7/events/A b.ics": {kind: targetItem, owner: 7, key: "events", name: "A b.ics"},
		"/calendars/7/events/x":       {kind: targetItem, owner: 7, key: "events", name: "x"},
		// 1.9.0: every other calendar and list, one's own or shared.
		"/calendars/7/e-1/":                  {kind: targetCollection, owner: 7, key: "e-1"},
		"/calendars/7/t-9007199254740991":    {kind: targetCollection, owner: 7, key: "t-9007199254740991"},
		"/calendars/7/e-123/a.ics":           {kind: targetItem, owner: 7, key: "e-123", name: "a.ics"},
		"/principals/9007199254740991/":      {kind: targetPrincipal, owner: 9007199254740991},
	} {
		if got, err := parsePath(p); err != nil || got != want {
			t.Errorf("parsePath(%q) = %+v %v, want %+v", p, got, err, want)
		}
	}
	for _, p := range []string{"/principals/", "/principals/07/", "/principals/0/", "/principals/-1/", "/principals/7/x",
		"/calendars/x/", "/calendars/7/notes/", "/calendars/7/events/a.ics/", "/calendars/7/events/a/b.ics",
		"/calendars/7/events/..", "/calendars/7//events/", "/other/7/", "/calendars/7/events/" + strings.Repeat("a", 256),
		"/calendars/7/e-0/", "/calendars/7/e-01/", "/calendars/7/e-/", "/calendars/7/e-9007199254740992/", "/calendars/7/x-1/",
		"/calendars/7/E-1/", "/calendars/7/e-1-2/", "/calendars/7/t--1/", "/calendars/7/e-+1/", "/calendars/7/e-1/a.ics/",
		"/principals/9007199254740992/"} {
		if got, err := parsePath(p); err == nil {
			t.Errorf("parsePath(%q) = %+v, want an error", p, got)
		}
	}
	for key, want := range map[string]addon.SyncKind{"events": addon.SyncEvents, "e-4": addon.SyncEvents,
		"reminders": addon.SyncReminders, "t-4": addon.SyncReminders} {
		if got := (target{key: key}).syncKind(); got != want {
			t.Errorf("syncKind(%q) = %q, want %q", key, got, want)
		}
	}
	if got := itemHref(7, "events", "a b/é.ics"); got != "/api/v1/addons/caldav/calendars/7/events/a%20b%2F%C3%A9.ics" {
		t.Errorf("itemHref = %q", got)
	}
}

func TestPropfindDepthAndOptions(t *testing.T) {
	for v, want := range map[string]int{"": 1, "1": 1, "0": 0} {
		if got, err := propfindDepth(v); err != nil || got != want {
			t.Errorf("propfindDepth(%q) = %d %v", v, got, err)
		}
	}
	if _, err := propfindDepth("Infinity"); err != errDepthInfinity {
		t.Error("infinity accepted")
	}
	e := newEnv(t)
	w := e.do(http.MethodOptions, ev, "")
	if w.Code != http.StatusOK || w.Header().Get("DAV") != "1, 3, calendar-access" || w.Header().Get("Allow") != allowed {
		t.Fatalf("OPTIONS: %d %v", w.Code, w.Header())
	}
	wantErr(t, e.do("PROPFIND", ev, "", "Depth", "infinity"), http.StatusForbidden, "caldav_depth_infinity", "propfind-finite-depth")
}

// Anyone else's address is 404 for every method, and no source is asked.
func TestAnotherPersonIs404(t *testing.T) {
	e := newEnv(t)
	e.ev.Seed(camille, "a.ics", "a@x", []byte(event("a@x", "Secret")), time.Time{}, time.Time{})
	before := len(e.ev.Calls())
	for _, p := range []string{"/principals/8/", "/calendars/8/", "/calendars/8/events/", "/calendars/8/events/a.ics"} {
		for _, m := range []string{"OPTIONS", "PROPFIND", "PROPPATCH", "REPORT", "GET", "HEAD", "PUT", "DELETE", "MKCALENDAR"} {
			w := e.do(m, p, event("a@x", "Mine"))
			if w.Code != http.StatusNotFound {
				t.Errorf("%s %s: %d, want 404", m, p, w.Code)
			}
		}
	}
	if got := e.ev.Calls()[before:]; len(got) != 0 {
		t.Errorf("the source was asked %v", got)
	}
}

// Only a request made with a token reaches the calendars.
func TestSessionRefused(t *testing.T) {
	e := newEnv(t)
	e.h.Accounts[alex] = addon.Account{ID: alex, Username: "alex"}
	w := e.do("PROPFIND", "/", "")
	wantErr(t, w, http.StatusUnauthorized, "unauthenticated", "")
	if w.Header().Get("WWW-Authenticate") != realm {
		t.Errorf("challenge %q", w.Header().Get("WWW-Authenticate"))
	}
	_ = e.a.Stop(context.Background())
	wantErr(t, e.do("PROPFIND", "/", ""), http.StatusServiceUnavailable, "caldav_stopped", "")
}

func TestDiscovery(t *testing.T) {
	e := newEnv(t)
	wantIn(t, e.do("PROPFIND", "/", propfindOf(`<D:current-user-principal/>`), "Depth", "0"), http.StatusMultiStatus,
		`<D:current-user-principal><D:href>/api/v1/addons/caldav/principals/7/</D:href>`)
	wantIn(t, e.do("PROPFIND", "/principals/7/", propfindOf(`<D:resourcetype/><C:calendar-home-set/><D:displayname/><C:calendar-user-address-set/>`), "Depth", "0"),
		http.StatusMultiStatus, `<C:calendar-home-set><D:href>/api/v1/addons/caldav/calendars/7/</D:href>`,
		`<D:displayname>alex</D:displayname>`, `<D:principal/>`)
	home := e.do("PROPFIND", "/calendars/7/", propfindOf(`<D:resourcetype/><D:displayname/><C:supported-calendar-component-set/>`), "Depth", "1")
	wantIn(t, home, http.StatusMultiStatus, "/calendars/7/events/", "/calendars/7/reminders/", `<C:comp name="VTODO"/>`,
		`<D:displayname>Calendar</D:displayname>`, `<D:displayname>Reminders</D:displayname>`, "<C:calendar/>")

	// The Calendar removed: its collection disappears at the next request.
	e.h.Sources = []addon.SyncSource{e.rem}
	home = e.do("PROPFIND", "/calendars/7/", "", "Depth", "1")
	if strings.Contains(home.Body.String(), "/events/") {
		t.Errorf("events still listed: %s", home.Body.String())
	}
	for _, m := range []string{"PROPFIND", "REPORT", "GET", "PUT"} {
		wantErr(t, e.do(m, ev+"a.ics", event("a@x", "A")), http.StatusNotFound, "caldav_not_found", "")
	}
	wantErr(t, e.do("PROPFIND", ev, ""), http.StatusNotFound, "caldav_not_found", "")
}

func TestPropfindCollection(t *testing.T) {
	e := newEnv(t)
	e.h.Accounts[alex] = addon.Account{ID: alex, Username: "alex", Language: "fr", ByToken: true}
	etag := e.ev.Seed(alex, "a b.ics", "a@x", []byte(event("a@x", "Fish & chips")), time.Time{}, time.Time{})
	all := e.do("PROPFIND", ev, "", "Depth", "1")
	wantIn(t, all, http.StatusMultiStatus, "<D:displayname>Calendrier</D:displayname>", "<D:sync-token>urn:orrby:sync:events:",
		"<CS:getctag>", "/calendars/7/events/a%20b.ics", "<D:getetag>&#34;", "<D:write-content/>",
		"<C:max-resource-size>1048576</C:max-resource-size>", "<C:min-date-time>19000101T000000Z</C:min-date-time>")
	if strings.Contains(all.Body.String(), "<C:calendar-data>") || strings.Contains(all.Body.String(), "calendar-color>") {
		t.Errorf("allprop gave calendar-data or an unset colour: %s", all.Body.String())
	}
	data := e.do("PROPFIND", ev, propfindOf(`<D:getetag/><C:calendar-data/><X:nope xmlns:X="urn:x"/>`), "Depth", "1")
	wantIn(t, data, http.StatusMultiStatus, "SUMMARY:Fish &amp; chips&#xD;&#xA;", strings.ReplaceAll(etag, `"`, "&#34;"),
		`<X:nope xmlns:X="urn:x"/></D:prop><D:status>HTTP/1.1 404 Not Found</D:status>`)
	names := e.do("PROPFIND", ev+"a%20b.ics", xmlDcl+`<D:propfind xmlns:D="DAV:"><D:propname/></D:propfind>`, "Depth", "0")
	wantIn(t, names, http.StatusMultiStatus, "<D:getetag/>", "<D:getcontenttype/>")
	wantErr(t, e.do("PROPFIND", ev+"none.ics", "", "Depth", "0"), http.StatusNotFound, "caldav_not_found", "")
}

// A read-only token's collections say so: Apple and Thunderbird grey them.
func TestReadOnlyPrivileges(t *testing.T) {
	e := newEnv(t)
	e.h.CallerReadOnly = true
	w := e.do("PROPFIND", ev, propfindOf(`<D:current-user-privilege-set/>`), "Depth", "0")
	wantIn(t, w, http.StatusMultiStatus, "<D:read/>")
	if strings.Contains(w.Body.String(), "write") {
		t.Errorf("a read-only token may write: %s", w.Body.String())
	}
	p := e.do("PROPPATCH", ev, xmlDcl+`<D:propertyupdate xmlns:D="DAV:"><D:set><D:prop><D:displayname>Work</D:displayname></D:prop></D:set></D:propertyupdate>`)
	wantIn(t, p, http.StatusMultiStatus, "HTTP/1.1 403 Forbidden")
	if slices.Contains(e.ev.Calls(), "SetProps") {
		t.Error("a read-only PROPPATCH was kept")
	}
}

func proppatch(set, remove string) string {
	out := xmlDcl + `<D:propertyupdate xmlns:D="DAV:" xmlns:A="http://apple.com/ns/ical/">`
	if set != "" {
		out += `<D:set><D:prop>` + set + `</D:prop></D:set>`
	}
	if remove != "" {
		out += `<D:remove><D:prop>` + remove + `</D:prop></D:remove>`
	}
	return out + `</D:propertyupdate>`
}

func TestProppatch(t *testing.T) {
	e := newEnv(t)
	w := e.do("PROPPATCH", ev, proppatch(`<D:displayname>Work</D:displayname><A:calendar-color>#ff2968</A:calendar-color><A:calendar-order>3</A:calendar-order>`, ""))
	wantIn(t, w, http.StatusMultiStatus, "<D:displayname/><A:calendar-color/><A:calendar-order/></D:prop><D:status>HTTP/1.1 200 OK")
	wantIn(t, e.do("PROPFIND", ev, propfindOf(`<D:displayname/><A:calendar-color/><A:calendar-order/>`), "Depth", "0"),
		http.StatusMultiStatus, "<D:displayname>Work</D:displayname>", "<A:calendar-color>#FF2968FF</A:calendar-color>",
		"<A:calendar-order>3</A:calendar-order>")
	wantIn(t, e.do("PROPPATCH", ev, proppatch("", `<D:displayname/>`)), http.StatusMultiStatus, "200 OK")
	wantIn(t, e.do("PROPFIND", ev, propfindOf(`<D:displayname/>`), "Depth", "0"), http.StatusMultiStatus, "<D:displayname>Calendar</D:displayname>")

	// One refused property: 403 for it, 424 for the others, nothing kept.
	for _, bad := range []string{`<X:other xmlns:X="urn:x">1</X:other>`, `<A:calendar-color>red</A:calendar-color>`,
		"<D:displayname>a\tb</D:displayname>", "<D:displayname>a\u200eb</D:displayname>", `<D:displayname></D:displayname>`,
		"<D:displayname>" + strings.Repeat("é", 101) + "</D:displayname>", `<A:calendar-order>1000001</A:calendar-order>`,
		`<A:calendar-order>-1</A:calendar-order>`, `<D:displayname><D:x/></D:displayname>`} {
		calls := len(e.ev.Calls())
		w := e.do("PROPPATCH", ev, proppatch(`<A:calendar-order>9</A:calendar-order>`+bad, ""))
		wantIn(t, w, http.StatusMultiStatus, "HTTP/1.1 403 Forbidden", "<A:calendar-order/></D:prop><D:status>HTTP/1.1 424 Failed Dependency")
		if slices.Contains(e.ev.Calls()[calls:], "SetProps") {
			t.Errorf("%s: kept", bad)
		}
	}
	// Elsewhere: each property 403.
	for _, p := range []string{"/", "/principals/7/", "/calendars/7/"} {
		wantIn(t, e.do("PROPPATCH", p, proppatch(`<D:displayname>Work</D:displayname>`, "")), http.StatusMultiStatus, "403 Forbidden")
	}
	wantErr(t, e.do("PROPPATCH", ev, xmlDcl+`<D:propfind xmlns:D="DAV:"/>`), http.StatusBadRequest, "caldav_bad_xml", "")
}

func multiget(hrefs ...string) string {
	out := xmlDcl + `<C:calendar-multiget xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/><C:calendar-data/></D:prop>`
	for _, h := range hrefs {
		out += "<D:href>" + h + "</D:href>"
	}
	return out + "</C:calendar-multiget>"
}

func TestMultiget(t *testing.T) {
	e := newEnv(t)
	e.ev.Seed(alex, "a.ics", "a@x", []byte(event("a@x", "A")), time.Time{}, time.Time{})
	e.ev.Seed(alex, "b é.ics", "b@x", []byte(event("b@x", "B")), time.Time{}, time.Time{})
	e.ev.Seed(camille, "c.ics", "c@x", []byte(event("c@x", "C")), time.Time{}, time.Time{})
	e.rem.Seed(alex, "a.ics", "t@x", []byte(todo("t@x")), time.Time{}, time.Time{})
	p := "/api/v1/addons/caldav"
	w := e.do("REPORT", ev, multiget(p+ev+"a.ics", "https://orrby.example"+p+ev+"b%20%C3%A9.ics", p+ev+"none.ics",
		p+"/calendars/7/reminders/a.ics", p+"/calendars/8/events/c.ics", p+"/calendars/8/../7/events/a.ics"), "Depth", "1")
	wantIn(t, w, http.StatusMultiStatus, "SUMMARY:A", "SUMMARY:B", "/calendars/7/events/b%20%C3%A9.ics")
	body := w.Body.String()
	if strings.Count(body, "404 Not Found") != 4 || strings.Contains(body, "SUMMARY:C") || strings.Contains(body, "VTODO") {
		t.Errorf("multiget: %s", body)
	}
	many := make([]string, 1001)
	for i := range many {
		many[i] = fmt.Sprintf("%s%sx%d.ics", p, ev, i)
	}
	wantErr(t, e.do("REPORT", ev, multiget(many...)), http.StatusForbidden, "caldav_too_many_hrefs", "number-of-matches-within-limits")
	wantIn(t, e.do("REPORT", ev, multiget(many[:1000]...)), http.StatusMultiStatus, "x999.ics")
	wantErr(t, e.do("REPORT", "/calendars/7/", multiget(p+ev+"a.ics")), http.StatusForbidden, "caldav_unsupported_report", "supported-report")
	wantErr(t, e.do("REPORT", ev, xmlDcl+`<D:expand-property xmlns:D="DAV:"/>`), http.StatusForbidden, "caldav_unsupported_report", "supported-report")
}

func query(inner string) string {
	return xmlDcl + `<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/></D:prop>` +
		`<C:filter><C:comp-filter name="VCALENDAR">` + inner + `</C:comp-filter></C:filter></C:calendar-query>`
}

func TestQuery(t *testing.T) {
	e := newEnv(t)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 9, 0, 0, 0, time.UTC) }
	e.ev.Seed(alex, "a.ics", "a@x", []byte(event("a@x", "Dentist")), day(10), day(10).Add(time.Hour))
	e.ev.Seed(alex, "b.ics", "b@x", []byte(event("b@x", "Lunch")), day(20), day(20).Add(time.Hour))
	got := func(w *httptest.ResponseRecorder) []string {
		t.Helper()
		wantIn(t, w, http.StatusMultiStatus)
		var out []string
		for _, n := range []string{"a.ics", "b.ics"} {
			if strings.Contains(w.Body.String(), ev+n) {
				out = append(out, n)
			}
		}
		return out
	}
	if g := got(e.do("REPORT", ev, query(`<C:comp-filter name="VEVENT"><C:time-range start="20261215T000000Z" end="20261225T000000Z"/></C:comp-filter>`), "Depth", "1")); !slices.Equal(g, []string{"b.ics"}) {
		t.Errorf("time-range: %v", g)
	}
	if g := got(e.do("REPORT", ev, query(`<C:comp-filter name="VEVENT"><C:prop-filter name="SUMMARY"><C:text-match>DENT</C:text-match></C:prop-filter></C:comp-filter>`))); !slices.Equal(g, []string{"a.ics"}) {
		t.Errorf("text-match: %v", g)
	}
	if g := got(e.do("REPORT", ev, query(`<C:comp-filter name="VEVENT"><C:prop-filter name="SUMMARY"><C:text-match negate-condition="yes" collation="i;octet">Dent</C:text-match></C:prop-filter></C:comp-filter>`))); !slices.Equal(g, []string{"b.ics"}) {
		t.Errorf("negate: %v", g)
	}
	if g := got(e.do("REPORT", ev, query(`<C:comp-filter name="VEVENT"><C:prop-filter name="LOCATION"><C:is-not-defined/></C:prop-filter></C:comp-filter>`))); len(g) != 2 {
		t.Errorf("is-not-defined: %v", g)
	}
	if g := got(e.do("REPORT", ev, query(`<C:comp-filter name="VEVENT"><C:prop-filter name="UID"><C:text-match collation="i;octet">b@x</C:text-match></C:prop-filter></C:comp-filter>`))); !slices.Equal(g, []string{"b.ics"}) {
		t.Errorf("uid: %v", g)
	}
	calls := len(e.ev.Calls())
	if g := got(e.do("REPORT", ev, query(`<C:comp-filter name="VTODO"/>`))); len(g) != 0 || len(e.ev.Calls()) != calls {
		t.Errorf("VTODO on events: %v", g)
	}
	for inner, want := range map[string][2]string{
		`<C:comp-filter name="VEVENT"><C:prop-filter name="ATTENDEE"><C:param-filter name="PARTSTAT"/></C:prop-filter></C:comp-filter>`:                           {"caldav_unsupported_filter", "supported-filter"},
		`<C:comp-filter name="VEVENT"><C:comp-filter name="VALARM"/></C:comp-filter>`:                                                                             {"caldav_unsupported_filter", "supported-filter"},
		`<C:comp-filter name="VEVENT"><C:prop-filter name="DTSTART"><C:time-range start="20260101T000000Z"/></C:prop-filter></C:comp-filter>`:                     {"caldav_unsupported_filter", "supported-filter"},
		`<C:comp-filter name="VEVENT"><C:prop-filter name="SUMMARY"><C:text-match collation="i;unicode-casemap">a</C:text-match></C:prop-filter></C:comp-filter>`: {"caldav_unsupported_collation", "supported-collation"},
		`<C:comp-filter name="VEVENT"><C:time-range start="2026-01-01"/></C:comp-filter>`:                                                                         {"caldav_invalid_filter", "valid-filter"},
	} {
		wantErr(t, e.do("REPORT", ev, query(inner)), http.StatusForbidden, want[0], want[1])
	}
}

func syncReport(token string) string {
	return xmlDcl + `<D:sync-collection xmlns:D="DAV:"><D:sync-token>` + token + `</D:sync-token><D:sync-level>1</D:sync-level><D:prop><D:getetag/></D:prop></D:sync-collection>`
}

var tokenIn = func(body string) string {
	_, rest, _ := strings.Cut(body, "<D:sync-token>")
	tok, _, _ := strings.Cut(rest, "<")
	return tok
}

func TestSyncCollection(t *testing.T) {
	e := newEnv(t)
	e.ev.Seed(alex, "a.ics", "a@x", []byte(event("a@x", "A")), time.Time{}, time.Time{})
	e.ev.Seed(alex, "b.ics", "b@x", []byte(event("b@x", "B")), time.Time{}, time.Time{})
	first := e.do("REPORT", ev, syncReport(""))
	wantIn(t, first, http.StatusMultiStatus, ev+"a.ics", ev+"b.ics", "<D:sync-token>urn:orrby:sync:events:00000000.1:2</D:sync-token>")
	tok := tokenIn(first.Body.String())
	wantIn(t, e.do(http.MethodPut, ev+"c.ics", event("c@x", "C"), "Content-Type", "text/calendar; charset=utf-8"), http.StatusCreated)
	if w := e.do(http.MethodDelete, ev+"a.ics", ""); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE: %d", w.Code)
	}
	next := e.do("REPORT", ev, syncReport(tok))
	wantIn(t, next, http.StatusMultiStatus, ev+"c.ics", "<D:response><D:href>/api/v1/addons/caldav"+ev+"a.ics</D:href><D:status>HTTP/1.1 404 Not Found</D:status>")
	if strings.Contains(next.Body.String(), "b.ics") {
		t.Errorf("b.ics did not change: %s", next.Body.String())
	}
	for _, bad := range []string{"urn:orrby:sync:reminders:00000000.1:2", "urn:orrby:sync:events:00000000.1:99", "nonsense", strings.Replace(tok, "00000000", "0000000a", 1)} {
		wantErr(t, e.do("REPORT", ev, syncReport(bad)), http.StatusForbidden, "caldav_valid_sync_token", "valid-sync-token")
	}
	e.ev.SetFloor(alex, 3)
	wantErr(t, e.do("REPORT", ev, syncReport(tok)), http.StatusForbidden, "caldav_valid_sync_token", "valid-sync-token")
	// Depth: 0, 1 and none answer the same; infinity and junk stay refused.
	wantErr(t, e.do("REPORT", ev, syncReport(""), "Depth", "infinity"), http.StatusBadRequest, "caldav_bad_depth", "")
	wantErr(t, e.do("REPORT", ev, syncReport(""), "Depth", "2"), http.StatusBadRequest, "caldav_bad_depth", "")
	wantErr(t, e.do("REPORT", ev, strings.Replace(syncReport(""), ">1<", ">infinite<", 1)), http.StatusForbidden, "caldav_unsupported_sync_level", "sync-traversal-supported")
}

func TestSyncCollectionDepth(t *testing.T) {
	e := newEnv(t)
	wantIn(t, e.do(http.MethodPut, ev+"a.ics", event("a@x", "A"), "Content-Type", "text/calendar; charset=utf-8"), http.StatusCreated)
	plain := e.do("REPORT", ev, syncReport(""))
	wantIn(t, plain, http.StatusMultiStatus, ev+"a.ics")
	for _, d := range []string{"0", "1"} {
		w := e.do("REPORT", ev, syncReport(""), "Depth", d)
		wantIn(t, w, http.StatusMultiStatus, ev+"a.ics")
		if w.Body.String() != plain.Body.String() {
			t.Errorf("Depth %s answers differently from none:\n%s\n%s", d, w.Body.String(), plain.Body.String())
		}
	}
}

func TestGetPutDelete(t *testing.T) {
	e := newEnv(t)
	body := event("a@x", "A")
	put := e.do(http.MethodPut, ev+"a.ics", body, "Content-Type", "text/calendar", "If-None-Match", "*")
	wantIn(t, put, http.StatusCreated)
	etag := put.Header().Get("ETag")
	get := e.do(http.MethodGet, ev+"a.ics", "")
	if get.Code != http.StatusOK || get.Body.String() != body || get.Header().Get("ETag") != etag ||
		get.Header().Get("Content-Type") != "text/calendar; charset=utf-8" || get.Header().Get("Cache-Control") != "private, no-cache" ||
		get.Header().Get("Last-Modified") == "" {
		t.Fatalf("GET: %d %v %q", get.Code, get.Header(), get.Body.String())
	}
	if w := e.do(http.MethodGet, ev+"a.ics", "", "If-None-Match", etag); w.Code != http.StatusNotModified {
		t.Errorf("If-None-Match: %d", w.Code)
	}
	if w := e.do(http.MethodHead, ev+"a.ics", ""); w.Code != http.StatusOK || w.Body.Len() != 0 || w.Header().Get("Content-Length") != fmt.Sprint(len(body)) {
		t.Errorf("HEAD: %d %v", w.Code, w.Header())
	}
	wantIn(t, e.do(http.MethodPut, ev+"a.ics", event("a@x", "A2"), "If-Match", etag), http.StatusNoContent)
	for _, h := range [][]string{{"If-Match", etag}, {"If-Match", "W/" + e.do(http.MethodGet, ev+"a.ics", "").Header().Get("ETag")}, {"If-None-Match", "*"}} {
		wantErr(t, e.do(http.MethodPut, ev+"a.ics", body, h...), http.StatusPreconditionFailed, "caldav_precondition_failed", "")
	}
	wantErr(t, e.do(http.MethodPut, ev+"new.ics", body, "If-Match", "*"), http.StatusPreconditionFailed, "caldav_precondition_failed", "")
	wantErr(t, e.do(http.MethodDelete, ev+"a.ics", "", "If-Match", etag), http.StatusPreconditionFailed, "caldav_precondition_failed", "")
	if w := e.do(http.MethodDelete, ev+"a.ics", ""); w.Code != http.StatusNoContent {
		t.Errorf("DELETE: %d", w.Code)
	}
	wantErr(t, e.do(http.MethodDelete, ev+"a.ics", ""), http.StatusNotFound, "caldav_not_found", "")
	wantErr(t, e.do(http.MethodGet, ev+"a.ics", ""), http.StatusNotFound, "caldav_not_found", "")
	for _, p := range []string{ev, "/calendars/7/", "/"} {
		w := e.do(http.MethodGet, p, "")
		wantErr(t, w, http.StatusMethodNotAllowed, "caldav_method_not_allowed", "")
		if w.Header().Get("Allow") == "" {
			t.Errorf("GET %s: no Allow", p)
		}
	}
	for _, m := range []string{"MKCALENDAR", "MKCOL", "MOVE", "COPY", "LOCK", "UNLOCK", "ACL", "POST"} {
		w := e.do(m, ev, "")
		wantErr(t, w, http.StatusMethodNotAllowed, "caldav_method_not_allowed", "")
		if w.Header().Get("Allow") != allowed {
			t.Errorf("%s: Allow %q", m, w.Header().Get("Allow"))
		}
	}
}

func TestPutRefusals(t *testing.T) {
	e := newEnv(t)
	put := func(name, body string, hdr ...string) *httptest.ResponseRecorder {
		return e.do(http.MethodPut, ev+name, body, hdr...)
	}
	wantErr(t, put("a.ics", event("a@x", "A"), "Content-Type", "application/json"), http.StatusForbidden, "caldav_wrong_type", "supported-calendar-data")
	wantErr(t, put("a.ics", event("a@x", strings.Repeat("a", 1<<20))), http.StatusRequestEntityTooLarge, "caldav_resource_too_large", "max-resource-size")
	wantErr(t, put("a.ics", "not a calendar"), http.StatusForbidden, "caldav_invalid_data", "valid-calendar-data")
	wantErr(t, put("a.ics", todo("t@x")), http.StatusForbidden, "caldav_wrong_component", "supported-calendar-component")
	wantErr(t, put("a.ics", strings.Replace(event("a@x", "A"), "VERSION:2.0", "VERSION:2.0\r\nMETHOD:REQUEST", 1)), http.StatusForbidden, "caldav_invalid_object", "valid-calendar-object-resource")
	wantIn(t, put("a.ics", event("a@x", "A")), http.StatusCreated)
	w := put("b.ics", event("a@x", "B"))
	wantErr(t, w, http.StatusForbidden, "caldav_uid_conflict", "no-uid-conflict")
	if !strings.Contains(w.Body.String(), "<D:href>/api/v1/addons/caldav/calendars/7/events/a.ics</D:href>") {
		t.Errorf("no href of the other: %s", w.Body.String())
	}
	e.ev.Err = &addon.SyncError{Status: http.StatusInsufficientStorage, Code: "calendar_too_many", Element: "{DAV:}quota-not-exceeded"}
	wantErr(t, put("c.ics", event("c@x", "Private title")), http.StatusInsufficientStorage, "calendar_too_many", "quota-not-exceeded")
	log := e.log.String()
	if !strings.Contains(log, "caldav: put refused") || !strings.Contains(log, "code=calendar_too_many") ||
		!strings.Contains(log, "collection=events") || strings.Contains(log, "Private title") {
		t.Errorf("log: %s", log)
	}
}

// Hostile XML is refused before anything is read of a source.
func TestHostileXML(t *testing.T) {
	e := newEnv(t)
	deep := strings.Repeat("<D:x>", 25) + strings.Repeat("</D:x>", 25)
	wide := strings.Repeat("<D:x/>", 5001)
	calls := len(e.ev.Calls())
	for body, want := range map[string]*davError{
		`<?xml version="1.0"?><!DOCTYPE D:propfind [<!ENTITY a "b">]><D:propfind xmlns:D="DAV:"><D:prop>&a;</D:prop></D:propfind>`: errBadXML,
		`<?xml version="1.0"?><!DOCTYPE D:propfind><D:propfind xmlns:D="DAV:"><D:prop><D:getetag/></D:prop></D:propfind>`:          errBadXML,
		`<D:propfind xmlns:D="DAV:"><D:prop>&undefined;</D:prop></D:propfind>`:                                                     errBadXML,
		`<D:propfind xmlns:D="DAV:"><D:prop>`:                                                         errBadXML,
		`<D:propfind xmlns:D="DAV:"/><D:propfind xmlns:D="DAV:"/>`:                                    errBadXML,
		`<D:propfind xmlns:D="DAV:"><D:prop>` + deep + `</D:prop></D:propfind>`:                       errXMLTooComplex,
		`<D:propfind xmlns:D="DAV:"><D:prop>` + wide + `</D:prop></D:propfind>`:                       errXMLTooComplex,
		`<D:propfind xmlns:D="DAV:"><D:prop>` + strings.Repeat("a", 9<<10) + `</D:prop></D:propfind>`: errXMLTooComplex,
		`<D:propfind xmlns:D="DAV:"><!--` + strings.Repeat("a", 300<<10) + `--></D:propfind>`:         errBodyTooLarge,
	} {
		for _, m := range []string{"PROPFIND", "REPORT", "PROPPATCH"} {
			wantErr(t, e.do(m, ev, body, "Depth", "0"), want.status, want.code, "")
		}
	}
	if len(e.ev.Calls()) != calls {
		t.Errorf("a source was read: %v", e.ev.Calls()[calls:])
	}
	// 5,000 elements and a depth of 24 pass.
	// 5,000 elements, out of the D:prop (200 properties at most, #71).
	ok := `<D:propfind xmlns:D="DAV:"><D:prop><D:getetag/></D:prop><D:pad>` + strings.Repeat("<D:x/>", 4996) + `</D:pad></D:propfind>`
	wantIn(t, e.do("PROPFIND", ev, ok, "Depth", "0"), http.StatusMultiStatus)
	ok = `<D:propfind xmlns:D="DAV:"><D:prop>` + strings.Repeat("<D:x>", 22) + strings.Repeat("</D:x>", 22) + `</D:prop></D:propfind>`
	wantIn(t, e.do("PROPFIND", ev, ok, "Depth", "0"), http.StatusMultiStatus)
}

// A source that fails after the answer started cuts the connection rather
// than end a multistatus that looks whole.
func TestCutAnswer(t *testing.T) {
	e := newEnv(t)
	e.h.Sources = []addon.SyncSource{failing{e.ev}}
	e.ev.Seed(alex, "a.ics", "a@x", []byte(event("a@x", "A")), time.Time{}, time.Time{})
	defer func() {
		if r := recover(); r != http.ErrAbortHandler { //nolint:errorlint // a sentinel compared as net/http does
			t.Fatalf("recovered %v, want http.ErrAbortHandler", r)
		}
	}()
	e.do("PROPFIND", ev, "", "Depth", "1")
	t.Fatal("no abort")
}

type failing struct{ *addontest.SyncSource }

func (f failing) Items(ctx context.Context, owner addon.UserID, key string, withData bool, fn func(addon.SyncItem) error) error {
	if err := f.SyncSource.Items(ctx, owner, key, withData, fn); err != nil {
		return err
	}
	return fmt.Errorf("the disk went away")
}
