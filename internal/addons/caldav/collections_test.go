package caldav

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// The collections of 1.9.0: several calendars and lists, one's own and
// those shared, each at its own address, on the fake source.

const sam addon.UserID = 9

const (
	home    = "/calendars/7/"
	fam     = "/calendars/7/e-456/" // sam's "Famille", shared with alex to read
	samOld  = "/calendars/7/e-789/" // sam's calendar of before 1.9.0 (no name), shared to edit
	work    = "/calendars/7/e-123/" // alex's own "Travail"
	hiddenC = "/calendars/7/e-999/" // camille's, shared with alex, who hid it
	davNS   = ` xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:CS="http://calendarserver.org/ns/" xmlns:A="http://apple.com/ns/ical/"`
	full    = "<D:privilege><D:read/></D:privilege><D:privilege><D:write/></D:privilege><D:privilege><D:write-content/></D:privilege><D:privilege><D:bind/></D:privilege><D:privilege><D:unbind/></D:privilege>"
	ownerPr = full + "<D:privilege><D:write-properties/></D:privilege>"
	readPr  = "<D:privilege><D:read/></D:privilege>"
)

// newShareEnv is alex (7) with his own calendar "Travail" (e-123), sam's
// "Famille" (e-456) shared to read, sam's calendar of before 1.9.0
// (e-789, never named) shared to edit, and camille's e-999 shared but
// hidden by alex.
func newShareEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.h.Accounts[sam] = addon.Account{ID: sam, Username: "sam", Language: "en", ByToken: true}
	e.ev.Generation, e.ev.Epoch = "0a1b2c3d", 5
	e.rem.Generation, e.rem.Epoch = "0a1b2c3d", 6
	e.ev.AddCollection("e-123", alex, "alex", "Travail")
	e.ev.AddCollection("e-456", sam, "sam", "Famille")
	e.ev.Share("e-456", alex, addonshare.Read)
	e.ev.AddCollection("e-789", sam, "sam", "")
	e.ev.Share("e-789", alex, addonshare.Edit)
	e.ev.AddCollection("e-999", camille, "camille", "Club")
	e.ev.Share("e-999", alex, addonshare.Read)
	e.ev.Hide("e-999", alex, true)
	return e
}

// as makes who the caller.
func (e *env) as(who addon.UserID) { e.h.CallerID = who }

func TestHomeListing(t *testing.T) {
	e := newShareEnv(t)
	acc := e.h.Accounts[alex]
	acc.Language = "fr"
	e.h.Accounts[alex] = acc
	for p, c := range map[string]string{ev: "#FF0000", work: "#2563EB", fam: "#00FF00", "/calendars/7/reminders/": "#0E7490"} {
		set := `<A:calendar-color>` + c + `</A:calendar-color>`
		if p == ev {
			set += `<D:displayname>Perso</D:displayname>`
		}
		wantIn(t, e.do("PROPPATCH", p, proppatch(set, "")), http.StatusMultiStatus, "200 OK")
	}
	w := e.do("PROPFIND", home, propfindOf(`<D:resourcetype/><D:displayname/><D:owner/><D:current-user-privilege-set/><CS:getctag/><A:calendar-color/><C:supported-calendar-component-set/>`), "Depth", "1")
	ok := func(props string) string {
		return "<D:propstat><D:prop>" + props + "</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat>"
	}
	missing := func(props string) string {
		return "<D:propstat><D:prop>" + props + "</D:prop><D:status>HTTP/1.1 404 Not Found</D:status></D:propstat>"
	}
	resp := func(p string, stats ...string) string {
		return "<D:response><D:href>/api/v1/addons/caldav" + p + "</D:href>" + strings.Join(stats, "") + "</D:response>"
	}
	me := "<D:owner><D:href>/api/v1/addons/caldav/principals/7/</D:href></D:owner>"
	cal := "<D:resourcetype><D:collection/><C:calendar/></D:resourcetype>"
	priv := func(p string) string { return "<D:current-user-privilege-set>" + p + "</D:current-user-privilege-set>" }
	ctag := func(key, epoch string) string {
		return "<CS:getctag>urn:orrby:sync:" + key + ":0a1b2c3d." + epoch + ":0</CS:getctag>"
	}
	colour := func(c string) string { return "<A:calendar-color>" + c + "</A:calendar-color>" }
	vevent := `<C:supported-calendar-component-set><C:comp name="VEVENT"/></C:supported-calendar-component-set>`
	vtodo := `<C:supported-calendar-component-set><C:comp name="VTODO"/></C:supported-calendar-component-set>`
	want := xmlHeader + "<D:multistatus" + davNS + ">" +
		resp(home, ok("<D:resourcetype><D:collection/></D:resourcetype><D:displayname>Orrby</D:displayname>"+me+priv(readPr)),
			missing("<CS:getctag/><A:calendar-color/><C:supported-calendar-component-set/>")) +
		resp(ev, ok(cal+"<D:displayname>Perso</D:displayname>"+me+priv(ownerPr)+ctag("events", "5")+colour("#FF0000FF")+vevent)) +
		resp(work, ok(cal+"<D:displayname>Travail</D:displayname>"+me+priv(ownerPr)+ctag("e-123", "5")+colour("#2563EBFF")+vevent)) +
		resp(fam, ok(cal+"<D:displayname>Famille (sam)</D:displayname>"+priv(readPr)+ctag("e-456", "5")+colour("#00FF00FF")+vevent),
			missing("<D:owner/>")) +
		resp(samOld, ok(cal+"<D:displayname>Calendrier (sam)</D:displayname>"+priv(full)+ctag("e-789", "5")+vevent),
			missing("<D:owner/><A:calendar-color/>")) +
		resp("/calendars/7/reminders/", ok(cal+"<D:displayname>Rappels</D:displayname>"+me+priv(ownerPr)+ctag("reminders", "6")+colour("#0E7490FF")+vtodo)) +
		"</D:multistatus>"
	if w.Code != http.StatusMultiStatus || w.Body.String() != want {
		t.Fatalf("home:\n got %d %s\nwant %s", w.Code, w.Body.String(), want)
	}

	// The default names are in the language of the person asking.
	e.as(camille)
	w = e.do("PROPFIND", "/calendars/8/", propfindOf(`<D:displayname/>`), "Depth", "1")
	wantIn(t, w, http.StatusMultiStatus, "<D:displayname>Calendrier</D:displayname>", "<D:displayname>Rappels</D:displayname>", "<D:displayname>Club</D:displayname>")
	e.as(sam)
	e.ev.Share("e-123", sam, addonshare.Read)
	w = e.do("PROPFIND", "/calendars/9/", propfindOf(`<D:displayname/>`), "Depth", "1")
	wantIn(t, w, http.StatusMultiStatus, "<D:displayname>Calendar</D:displayname>", "<D:displayname>Reminders</D:displayname>",
		"<D:displayname>Famille</D:displayname>", "<D:displayname>Travail (alex)</D:displayname>")

	// Hidden when shared: absent from the home, and 404 like an unknown one.
	e.as(alex)
	body := e.do("PROPFIND", home, propfindOf(`<D:displayname/>`), "Depth", "1").Body.String()
	if strings.Contains(body, "e-999") || strings.Contains(body, "Club") {
		t.Errorf("a hidden collection is listed: %s", body)
	}
	unknown := e.do("PROPFIND", "/calendars/7/e-12345/", "", "Depth", "0")
	sameDAVAnswer(t, "hidden", e.do("PROPFIND", hiddenC, "", "Depth", "0"), unknown)
	e.ev.Share("e-999", alex, addonshare.None)
	e.ev.Hide("e-999", alex, false)
	sameDAVAnswer(t, "unshared", e.do("PROPFIND", hiddenC, "", "Depth", "0"), unknown)
	wantErr(t, unknown, http.StatusNotFound, "caldav_not_found", "")
}

// At most 50 collections of one's own and 100 in all per kind: the shared
// ones are cut in the order shown.
func TestHomeListingCap(t *testing.T) {
	e := newEnv(t)
	e.h.Accounts[sam] = addon.Account{ID: sam, Username: "sam", Language: "en", ByToken: true}
	var shared []string
	for i := 1; i <= 60; i++ {
		e.ev.AddCollection(fmt.Sprintf("e-%d", i), alex, "alex", fmt.Sprintf("Own %d", i))
	}
	for i := 1001; i <= 1070; i++ {
		key := fmt.Sprintf("e-%d", i)
		e.ev.AddCollection(key, sam, "sam", key)
		e.ev.Share(key, alex, addonshare.Read)
		shared = append(shared, key)
	}
	e.ev.Hide("e-1001", alex, true)
	shared = shared[1:]
	slices.Sort(shared) // the fake source shows them by owner, then key
	body := e.do("PROPFIND", home, propfindOf(`<D:displayname/>`), "Depth", "1").Body.String()
	hrefs := regexp.MustCompile(`<D:href>/api/v1/addons/caldav/calendars/7/([^<]*)</D:href>`).FindAllStringSubmatch(body, -1)
	own, others, rem := 0, []string{}, 0
	for _, h := range hrefs {
		key := strings.TrimSuffix(h[1], "/")
		switch key {
		case "", "events":
		case "reminders":
			rem++
		default:
			n := 0
			if _, err := fmt.Sscanf(key, "e-%d", &n); err != nil {
				t.Fatalf("key %q", key)
			}
			if n < 1000 {
				own++
			} else {
				others = append(others, key)
			}
		}
	}
	if own != 49 || rem != 1 || !slices.Equal(others, shared[:50]) {
		t.Fatalf("own %d (want 49 besides events), reminders %d, shared %v (want %v)", own, rem, others, shared[:50])
	}
	if got := capCollections(nil); len(got) != 0 {
		t.Errorf("capCollections(nil) = %v", got)
	}
}

// One's own calendar of before 1.9.0 has one address: events/, never also
// e-<its id>. A source that would serve it there too is answered 404.
type aliasing struct {
	*addontest.SyncSource
	alias string
}

func (a aliasing) Collections(ctx context.Context, p addon.UserID) ([]addon.SyncCollectionRef, error) {
	refs, err := a.SyncSource.Collections(ctx, p)
	return append(refs, addon.SyncCollectionRef{Key: a.alias, Level: addonshare.Owner, Owner: p}), err
}

func (a aliasing) Collection(ctx context.Context, p addon.UserID, key string) (addon.SyncCollection, error) {
	if key == a.alias {
		key = string(a.Kind)
	}
	return a.SyncSource.Collection(ctx, p, key)
}

func TestLegacyOneAddress(t *testing.T) {
	e := newShareEnv(t)
	e.h.Sources = []addon.SyncSource{aliasing{e.ev, "e-1"}, e.rem}
	e.ev.Seed(alex, "a.ics", "a@x", []byte(event("a@x", "A")), time.Time{}, time.Time{})
	wantIn(t, e.do("PROPFIND", ev, "", "Depth", "0"), http.StatusMultiStatus)
	for _, m := range []string{"PROPFIND", "REPORT", "PROPPATCH", "GET", "PUT", "DELETE"} {
		p, body := "/calendars/7/e-1/", ""
		switch m {
		case "GET", "DELETE":
			p += "a.ics"
		case "PUT":
			p, body = p+"b.ics", event("b@x", "B")
		case "REPORT":
			body = syncReport("")
		case "PROPPATCH":
			body = proppatch(`<A:calendar-color>#112233</A:calendar-color>`, "")
		}
		wantErr(t, e.do(m, p, body, "Depth", "0"), http.StatusNotFound, "caldav_not_found", "")
	}
	body := e.do("PROPFIND", home, propfindOf(`<D:displayname/>`), "Depth", "1").Body.String()
	if strings.Contains(body, "/e-1/") || strings.Count(body, "/calendars/7/events/") != 1 {
		t.Errorf("one's own calendar listed twice: %s", body)
	}
	// Someone else's calendar of before 1.9.0, shared: served under its id.
	wantIn(t, e.do("PROPFIND", samOld, "", "Depth", "0"), http.StatusMultiStatus, "urn:orrby:sync:e-789:")
	tok := func(key string) string { return tokenPrefix + key + ":a.1:2" }
	if !oneAddress("events", addon.SyncCollection{Level: addonshare.Owner, Token: tok("events")}) ||
		oneAddress("e-1", addon.SyncCollection{Level: addonshare.Owner, Token: tok("reminders")}) ||
		!oneAddress("e-1", addon.SyncCollection{Level: addonshare.Read, Token: tok("events")}) ||
		!oneAddress("e-1", addon.SyncCollection{Level: addonshare.Owner, Token: tok("e-1")}) {
		t.Error("oneAddress")
	}
}

// Another person's home is 404 for every method, even where a collection of
// theirs is shared with the caller: it is served under the caller's home.
func TestOtherHome(t *testing.T) {
	e := newShareEnv(t)
	e.ev.SeedIn("e-456", "a.ics", "a@x", []byte(event("a@x", "A")), time.Time{}, time.Time{})
	wantIn(t, e.do("PROPFIND", fam+"a.ics", "", "Depth", "0"), http.StatusMultiStatus)
	for _, p := range []string{"/calendars/9/", "/calendars/9/events/", "/calendars/9/e-456/", "/calendars/9/e-456/a.ics",
		"/calendars/9/e-123/", "/calendars/9/reminders/", "/principals/9/"} {
		for _, m := range []string{"PROPFIND", "REPORT", "PROPPATCH", "GET", "PUT", "DELETE", "OPTIONS", "MKCALENDAR"} {
			wantErr(t, e.do(m, p, "", "Depth", "0"), http.StatusNotFound, "caldav_not_found", "")
		}
	}
}

func TestPrivileges(t *testing.T) {
	for _, c := range []struct {
		kind     targetKind
		readOnly bool
		level    addonshare.Level
		want     string
	}{
		{targetHome, false, addonshare.Owner, readPr},
		{targetPrincipal, false, addonshare.Owner, readPr},
		{targetRoot, false, addonshare.Owner, readPr},
		{targetCollection, true, addonshare.Owner, readPr},
		{targetCollection, false, addonshare.Read, readPr},
		{targetCollection, false, addonshare.Edit, full},
		{targetCollection, false, addonshare.Owner, ownerPr},
		{targetCollection, false, addonshare.None, readPr},
		{targetItem, true, addonshare.Edit, readPr},
		{targetItem, false, addonshare.Read, readPr},
		{targetItem, false, addonshare.Edit, full},
		{targetItem, false, addonshare.Owner, ownerPr},
	} {
		r := resource{t: target{kind: c.kind}, who: addon.Account{ReadOnly: c.readOnly}, level: c.level}
		if got := privileges(r); got != c.want {
			t.Errorf("privileges(%v, read-only %v, %v) = %s, want %s", c.kind, c.readOnly, c.level, got, c.want)
		}
	}
	e := newShareEnv(t)
	for _, k := range []string{"e-456", "e-789", "e-123"} {
		e.ev.SeedIn(k, "a.ics", k+"@x", []byte(event(k+"@x", "A")), time.Time{}, time.Time{})
	}
	e.ev.Seed(alex, "a.ics", "a@x", []byte(event("a@x", "A")), time.Time{}, time.Time{})
	for p, want := range map[string]string{fam: readPr, samOld: full, work: ownerPr, ev: ownerPr} {
		for _, at := range []string{p, p + "a.ics"} {
			w := e.do("PROPFIND", at, propfindOf(`<D:current-user-privilege-set/>`), "Depth", "0")
			wantIn(t, w, http.StatusMultiStatus, "<D:current-user-privilege-set>"+want+"</D:current-user-privilege-set>")
		}
	}
	// A token that may only read: read everywhere, whatever the level.
	acc := e.h.Accounts[alex]
	acc.ReadOnly = true
	e.h.Accounts[alex] = acc
	for _, p := range []string{fam, samOld, work, ev} {
		wantIn(t, e.do("PROPFIND", p, propfindOf(`<D:current-user-privilege-set/>`), "Depth", "0"), http.StatusMultiStatus,
			"<D:current-user-privilege-set>"+readPr+"</D:current-user-privilege-set>")
	}
}

// needBody is the exact refusal of a write below Edit.
func needBody(href, privilege string) string {
	return xmlHeader + `<D:error xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:O="urn:orrby:caldav"><D:need-privileges><D:resource><D:href>` +
		href + `</D:href><D:privilege><D:` + privilege + `/></D:privilege></D:resource></D:need-privileges><O:code>caldav_read_only</O:code></D:error>`
}

func wantNeed(t *testing.T, w interface {
	Result() *http.Response
}, body, want string) {
	t.Helper()
	res := w.Result()
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusForbidden || body != want || res.Header.Get("Content-Type") != "application/xml; charset=utf-8" {
		t.Fatalf("got %d %q %s\nwant 403 %s", res.StatusCode, res.Header.Get("Content-Type"), body, want)
	}
}

func TestNeedPrivileges(t *testing.T) {
	e := newShareEnv(t)
	etag := e.ev.SeedIn("e-456", "a.ics", "a@x", []byte(event("a@x", "A")), time.Time{}, time.Time{})
	const base = "/api/v1/addons/caldav"
	for _, p := range []string{fam, samOld} {
		if p == samOld {
			e.ev.Share("e-789", alex, addonshare.Read) // the one of before 1.9.0, now to read
			e.ev.SeedIn("e-789", "a.ics", "o@x", []byte(event("o@x", "O")), time.Time{}, time.Time{})
		}
		bind, content, unbind := needBody(base+p, "bind"), needBody(base+p+"a.ics", "write-content"), needBody(base+p, "unbind")
		calls := len(e.ev.Calls())
		w := e.do(http.MethodPut, p+"new.ics", event("n@x", "N"), "Content-Type", "text/calendar")
		wantNeed(t, w, w.Body.String(), bind)
		if got := e.ev.Calls()[calls:]; slices.Contains(got, "Put") {
			t.Errorf("%s: the source was asked to write: %v", p, got)
		}
		// Check 0: the level comes before anything of the body or the
		// conditions, so that nothing is said of the text.
		for _, hdr := range [][]string{{"Content-Type", "application/json"}, {"If-None-Match", "*"}} {
			w = e.do(http.MethodPut, p+"new.ics", "not a calendar", hdr...)
			wantNeed(t, w, w.Body.String(), bind)
		}
		w = e.do(http.MethodPut, p+"new.ics", event("a@x", "same UID"))
		wantNeed(t, w, w.Body.String(), bind)
		for _, hdr := range [][]string{nil, {"If-Match", `"wrong"`}, {"If-Match", etag}} {
			w = e.do(http.MethodPut, p+"a.ics", "BEGIN:VCALENDAR", hdr...)
			wantNeed(t, w, w.Body.String(), content)
		}
		for _, hdr := range [][]string{nil, {"If-Match", `"wrong"`}} {
			w = e.do(http.MethodDelete, p+"a.ics", "", hdr...)
			wantNeed(t, w, w.Body.String(), unbind)
		}
		w = e.do(http.MethodDelete, p+"none.ics", "")
		wantNeed(t, w, w.Body.String(), unbind)
	}

	// From Edit to Read between two PUTs: the second is refused.
	e.ev.Share("e-789", alex, addonshare.Edit)
	put := e.do(http.MethodPut, samOld+"b.ics", event("b@x", "B"))
	wantIn(t, put, http.StatusCreated)
	e.ev.Share("e-789", alex, addonshare.Read)
	w := e.do(http.MethodPut, samOld+"b.ics", event("b@x", "B2"), "If-Match", put.Header().Get("ETag"))
	wantNeed(t, w, w.Body.String(), needBody(base+samOld+"b.ics", "write-content"))

	// A refusal from the source itself is written the same way.
	for _, c := range []struct{ privilege, href string }{{"bind", "/c/"}, {"write-content", "/c/a.ics"}, {"unbind", "/c/"}, {"", "/c/"}} {
		d := asDAVError(&addon.SyncError{Status: 403, Code: "caldav_read_only", Element: "{DAV:}need-privileges", Privilege: c.privilege}, "/c/", "/c/a.ics")
		if d == nil || d.href != c.href || d.privilege != c.privilege || d.status != 403 {
			t.Errorf("asDAVError(%q) = %+v", c.privilege, d)
		}
	}
	if d := asDAVError(&addon.SyncError{Status: 403, Code: "caldav_read_only", Element: "{DAV:}need-privileges", Privilege: "write-content"}, "/c/", ""); d.href != "/c/" {
		t.Errorf("write-content without an item: %+v", d)
	}
	if got := privilegeName("all"); got != "write" {
		t.Errorf("privilegeName = %q", got)
	}
}

func TestProppatchShared(t *testing.T) {
	e := newShareEnv(t)
	colourOf := func(p string) string {
		w := e.do("PROPFIND", p, propfindOf(`<A:calendar-color/><A:calendar-order/><D:displayname/>`), "Depth", "0")
		m := regexp.MustCompile(`<A:calendar-color>([^<]*)</A:calendar-color>`).FindStringSubmatch(w.Body.String())
		if m == nil {
			return ""
		}
		return m[1]
	}
	for _, p := range []string{fam, samOld} {
		// The colour and the order: kept, for the person only.
		w := e.do("PROPPATCH", p, proppatch(`<A:calendar-color>#123456</A:calendar-color><A:calendar-order>3</A:calendar-order>`, ""))
		wantIn(t, w, http.StatusMultiStatus, "HTTP/1.1 200 OK")
		if strings.Contains(w.Body.String(), "403") {
			t.Fatalf("%s: %s", p, w.Body.String())
		}
		wantIn(t, e.do("PROPFIND", p, propfindOf(`<A:calendar-color/><A:calendar-order/>`), "Depth", "0"), http.StatusMultiStatus,
			"<A:calendar-color>#123456FF</A:calendar-color>", "<A:calendar-order>3</A:calendar-order>")
		// A name: 403, the rest 424, nothing kept.
		w = e.do("PROPPATCH", p, proppatch(`<A:calendar-color>#654321</A:calendar-color><D:displayname>Mine</D:displayname>`, ""))
		wantIn(t, w, http.StatusMultiStatus, "<D:propstat><D:prop><A:calendar-color/></D:prop><D:status>HTTP/1.1 424 Failed Dependency</D:status></D:propstat>",
			"<D:propstat><D:prop><D:displayname/></D:prop><D:status>HTTP/1.1 403 Forbidden</D:status></D:propstat>")
		w = e.do("PROPPATCH", p, proppatch("", `<D:displayname/>`))
		wantIn(t, w, http.StatusMultiStatus, "HTTP/1.1 403 Forbidden")
		if got := colourOf(p); got != "#123456FF" {
			t.Errorf("%s: colour %q after a refused PROPPATCH", p, got)
		}
		// Removing the colour puts back none of one's own.
		wantIn(t, e.do("PROPPATCH", p, proppatch("", `<A:calendar-color/>`)), http.StatusMultiStatus, "HTTP/1.1 200 OK")
		if got := colourOf(p); got != "" {
			t.Errorf("%s: colour %q after its removal", p, got)
		}
	}
	// The owner's collection is untouched by what alex set.
	wantIn(t, e.do("PROPPATCH", fam, proppatch(`<A:calendar-color>#ABCDEF</A:calendar-color>`, "")), http.StatusMultiStatus, "200 OK")
	e.as(sam)
	w := e.do("PROPFIND", "/calendars/9/e-456/", propfindOf(`<A:calendar-color/><D:displayname/>`), "Depth", "0")
	wantIn(t, w, http.StatusMultiStatus, "<D:displayname>Famille</D:displayname>")
	if strings.Contains(w.Body.String(), "ABCDEF") {
		t.Errorf("alex's colour reached sam: %s", w.Body.String())
	}
	// The owner still names their own.
	wantIn(t, e.do("PROPPATCH", "/calendars/9/e-456/", proppatch(`<D:displayname>Family</D:displayname>`, "")), http.StatusMultiStatus, "200 OK")
	e.as(alex)
	wantIn(t, e.do("PROPPATCH", work, proppatch(`<D:displayname>Job</D:displayname>`, "")), http.StatusMultiStatus, "200 OK")
	wantIn(t, e.do("PROPFIND", fam, propfindOf(`<D:displayname/>`), "Depth", "0"), http.StatusMultiStatus, "<D:displayname>Family (sam)</D:displayname>")
	wantIn(t, e.do("PROPFIND", work, propfindOf(`<D:displayname/>`), "Depth", "0"), http.StatusMultiStatus, "<D:displayname>Job</D:displayname>")

	name := "x"
	for _, owner := range []bool{true, false} {
		props, st, ok := proppatchPlan(targetCollection, false, owner, []patchOp{{name: pDisplayName, value: name}, {name: pOrder, value: "2"}})
		if ok != owner || owner && (props.Name == nil || *props.Name != name) || !owner && (st[0] != 403 || st[1] != 424) {
			t.Errorf("proppatchPlan(owner %v) = %+v %v %v", owner, props, st, ok)
		}
	}
}

// A device synced before 1.9.0 keeps its token of "events": the next sync
// gives only what changed since, never the whole collection again.
func TestOldTokenAfterUpdate(t *testing.T) {
	e := newEnv(t)
	e.ev.Seed(alex, "a.ics", "a@x", []byte(event("a@x", "A")), time.Time{}, time.Time{})
	first := e.do("REPORT", ev, syncReport(""))
	tok := tokenIn(first.Body.String())
	if !strings.HasPrefix(tok, "urn:orrby:sync:events:") {
		t.Fatalf("token %q", tok)
	}
	// The update: other calendars, one shared, changes in them.
	e.h.Accounts[sam] = addon.Account{ID: sam, Username: "sam", Language: "en", ByToken: true}
	e.ev.AddCollection("e-123", alex, "alex", "Travail")
	e.ev.AddCollection("e-456", sam, "sam", "Famille")
	e.ev.Share("e-456", alex, addonshare.Edit)
	e.ev.SeedIn("e-123", "x.ics", "x@x", []byte(event("x@x", "X")), time.Time{}, time.Time{})
	wantIn(t, e.do(http.MethodPut, fam+"y.ics", event("y@x", "Y")), http.StatusCreated)
	w := e.do("REPORT", ev, syncReport(tok))
	wantIn(t, w, http.StatusMultiStatus, "<D:sync-token>"+tok+"</D:sync-token>")
	if strings.Count(w.Body.String(), "<D:response>") != 0 {
		t.Fatalf("the old token reloaded something: %s", w.Body.String())
	}
	e.ev.Seed(alex, "b.ics", "b@x", []byte(event("b@x", "B")), time.Time{}, time.Time{})
	w = e.do("REPORT", ev, syncReport(tok))
	if body := w.Body.String(); strings.Count(body, "<D:response>") != 1 || !strings.Contains(body, ev+"b.ics") {
		t.Fatalf("after the update: %s", body)
	}
	// A token of one collection is refused by another.
	wantErr(t, e.do("REPORT", work, syncReport(tok)), http.StatusForbidden, "caldav_valid_sync_token", "valid-sync-token")
}

// BenchmarkHomeHundredCollections measures a PROPFIND of the home over 100
// collections of the fake source: one Collection per collection (N+1).
func BenchmarkHomeHundredCollections(b *testing.B) {
	ev, rem := addontest.NewSyncSource(addon.SyncEvents), addontest.NewSyncSource(addon.SyncReminders)
	h := &addontest.Host{AddonID: ID, CallerID: alex, Sources: []addon.SyncSource{ev, rem},
		Accounts: map[addon.UserID]addon.Account{alex: {ID: alex, Username: "alex", Language: "en", ByToken: true}}}
	a := New()
	if err := a.Start(context.Background(), h); err != nil {
		b.Fatal(err)
	}
	for i := 1; i < 50; i++ {
		ev.AddCollection(fmt.Sprintf("e-%d", i), alex, "alex", fmt.Sprintf("Own %d", i))
	}
	for i := 1000; i < 1050; i++ {
		key := fmt.Sprintf("e-%d", i)
		ev.AddCollection(key, sam, "sam", key)
		ev.Share(key, alex, addonshare.Read)
	}
	body := propfindOf(`<D:resourcetype/><D:displayname/><D:owner/><D:current-user-privilege-set/><CS:getctag/><A:calendar-color/><C:supported-calendar-component-set/>`)
	b.ResetTimer()
	for b.Loop() {
		r, _ := http.NewRequestWithContext(context.Background(), "PROPFIND", home, strings.NewReader(body))
		r.Header.Set("Depth", "1")
		w := &countingWriter{h: http.Header{}}
		a.Handler().ServeHTTP(w, r)
		if w.code != http.StatusMultiStatus || w.n < 100 {
			b.Fatalf("%d, %d bytes", w.code, w.n)
		}
	}
}

type countingWriter struct {
	h    http.Header
	code int
	n    int
}

func (w *countingWriter) Header() http.Header         { return w.h }
func (w *countingWriter) WriteHeader(code int)        { w.code = code }
func (w *countingWriter) Write(p []byte) (int, error) { w.n += len(p); return len(p), nil }

// Each request of 1.6.0 after 1.9.0 (the contract's table), on the
// calendar of before 1.9.0, one of one's own and one shared to read.
func TestEachRequestAfter190(t *testing.T) {
	e := newShareEnv(t)
	for _, p := range []string{ev, work, fam} {
		key := strings.TrimSuffix(strings.TrimPrefix(p, home), "/")
		uid := key + "@x"
		var etag string
		if p == ev {
			etag = e.ev.Seed(alex, "a.ics", uid, []byte(event(uid, "A")), time.Time{}, time.Time{})
		} else {
			etag = e.ev.SeedIn(key, "a.ics", uid, []byte(event(uid, "A")), time.Time{}, time.Time{})
		}
		w := e.do(http.MethodOptions, p, "")
		if w.Code != http.StatusOK || w.Header().Get("DAV") != "1, 3, calendar-access" {
			t.Errorf("%s OPTIONS: %d %v", p, w.Code, w.Header())
		}
		wantIn(t, e.do("PROPFIND", p, propfindOf(`<CS:getctag/><D:sync-token/>`), "Depth", "0"), http.StatusMultiStatus,
			"<CS:getctag>urn:orrby:sync:"+key+":", "<D:sync-token>urn:orrby:sync:"+key+":")
		wantIn(t, e.do("PROPFIND", p, propfindOf(`<D:getetag/>`), "Depth", "1"), http.StatusMultiStatus, "<D:getetag>"+esc(etag)+"</D:getetag>")
		// A multiget keeps to the collection: an href of another is 404.
		hrefs := []string{prefix + p + "a.ics"}
		for _, q := range []string{ev, work, fam} {
			if q != p {
				hrefs = append(hrefs, prefix+q+"a.ics")
			}
		}
		mg := e.do("REPORT", p, multiget(hrefs...))
		wantIn(t, mg, http.StatusMultiStatus, prefix+p+"a.ics</D:href><D:propstat>")
		if n := strings.Count(mg.Body.String(), "HTTP/1.1 404 Not Found</D:status></D:response>"); n != 2 {
			t.Errorf("%s multiget: %d answered 404, want 2: %s", p, n, mg.Body.String())
		}
		wantIn(t, e.do("REPORT", p, query(`<C:comp-filter name="VEVENT"><C:prop-filter name="UID"><C:text-match collation="i;octet">`+uid+`</C:text-match></C:prop-filter></C:comp-filter>`)),
			http.StatusMultiStatus, p+"a.ics")
		all := e.do("REPORT", p, syncReport(""))
		wantIn(t, all, http.StatusMultiStatus, p+"a.ics", "<D:sync-token>urn:orrby:sync:"+key+":")
		get := e.do(http.MethodGet, p+"a.ics", "")
		if get.Code != http.StatusOK || get.Header().Get("ETag") != etag || get.Body.String() != event(uid, "A") {
			t.Errorf("%s GET: %d %q", p, get.Code, get.Header().Get("ETag"))
		}
		if head := e.do(http.MethodHead, p+"a.ics", ""); head.Code != http.StatusOK || head.Body.Len() != 0 {
			t.Errorf("%s HEAD: %d", p, head.Code)
		}
		wantErr(t, e.do("MKCALENDAR", p, ""), http.StatusMethodNotAllowed, "caldav_method_not_allowed", "")
		if p == fam {
			continue // the writes below Edit: TestNeedPrivileges
		}
		wantIn(t, e.do(http.MethodPut, p+"n.ics", event("n-"+uid, "N"), "If-None-Match", "*"), http.StatusCreated)
		put := e.do(http.MethodPut, p+"a.ics", event(uid, "A2"), "If-Match", etag)
		if put.Code != http.StatusNoContent {
			t.Fatalf("%s PUT If-Match: %d %s", p, put.Code, put.Body.String())
		}
		wantErr(t, e.do(http.MethodPut, p+"a.ics", event(uid, "A3"), "If-Match", etag), http.StatusPreconditionFailed, "caldav_precondition_failed", "")
		wantErr(t, e.do(http.MethodPut, p+"c.ics", event(uid, "C")), http.StatusForbidden, "caldav_uid_conflict", "no-uid-conflict")
		// The UID of another calendar: a new item here (Apple moving one).
		wantIn(t, e.do(http.MethodPut, p+"m.ics", event("moved@x", "M")), http.StatusCreated)
		next := e.do("REPORT", p, syncReport(tokenIn(all.Body.String())))
		wantIn(t, next, http.StatusMultiStatus, p+"n.ics", p+"a.ics", p+"m.ics")
		if w := e.do(http.MethodDelete, p+"n.ics", ""); w.Code != http.StatusNoContent {
			t.Errorf("%s DELETE: %d", p, w.Code)
		}
		gone := e.do("REPORT", p, syncReport(tokenIn(next.Body.String())))
		wantIn(t, gone, http.StatusMultiStatus, p+"n.ics</D:href><D:status>HTTP/1.1 404 Not Found")
	}
	// The shared one becomes invisible: 404 at the next request, gone from
	// the home.
	e.ev.Share("e-456", alex, addonshare.None)
	wantErr(t, e.do("REPORT", fam, syncReport("")), http.StatusNotFound, "caldav_not_found", "")
	wantErr(t, e.do(http.MethodGet, fam+"a.ics", ""), http.StatusNotFound, "caldav_not_found", "")
	if body := e.do("PROPFIND", home, "", "Depth", "1").Body.String(); strings.Contains(body, "e-456") {
		t.Errorf("an unshared collection is listed: %s", body)
	}
}
