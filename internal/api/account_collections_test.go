package api

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeCollection is one calendar (or list) of the fake component.
type fakeCollection struct {
	ID, Name, Colour, Level, Owner string
	Legacy                         bool
	ICS                            string // what its export answers
	ExportStatus                   int    // 0: 200
}

// fakeCollections is a stateful stand-in for the Calendrier (or Rappels)
// component, with the 1.9.0 routes the archive uses, per signed-in account:
// the listing, the export, the creation, the import and the deletion of a
// collection, and the old default-calendar routes of 1.8.0.
type fakeCollections struct {
	mu         sync.Mutex
	route, key string // "/calendars" and "calendars"
	item       string // "VEVENT"
	by         map[string][]*fakeCollection
	next       int
	cap        int // the most collections one account owns (409 beyond)
	listStatus int // when set, the listing answers it
	calls      []string
	bodies     map[string]string // "user METHOD path" -> body
}

func newFakeCollections(route, key, item string) *fakeCollections {
	return &fakeCollections{route: route, key: key, item: item, by: map[string][]*fakeCollection{},
		next: 1000, cap: 50, bodies: map[string]string{}}
}

func ics(item string, uids ...string) string {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\n")
	for _, u := range uids {
		b.WriteString("BEGIN:" + item + "\r\nUID:" + u + "\r\nEND:" + item + "\r\n")
	}
	b.WriteString("END:VCALENDAR\r\n")
	return b.String()
}

func (f *fakeCollections) put(user string, cs ...*fakeCollection) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range cs {
		if c.ID == "" {
			f.next++
			c.ID = strconv.Itoa(f.next)
		}
		if c.Level == "" {
			c.Level = "owner"
		}
		f.by[user] = append(f.by[user], c)
	}
}

func (f *fakeCollections) names(user string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.by[user] {
		if c.Level == "owner" {
			out = append(out, c.Name)
		}
	}
	return out
}

func (f *fakeCollections) find(user, id string) *fakeCollection {
	for _, c := range f.by[user] {
		if c.ID == id {
			return c
		}
	}
	return nil
}

func (f *fakeCollections) legacy(user string) *fakeCollection {
	for _, c := range f.by[user] {
		if c.Legacy && c.Level == "owner" {
			return c
		}
	}
	return nil
}

var collectionPath = regexp.MustCompile(`^/(?:calendars|lists)/([^/]+)(?:/(export)|/import/(merge|replace))?$`)

func (f *fakeCollections) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u, _ := RequestUser(r.Context())
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, u.Username+" "+r.Method+" "+r.URL.Path)
	f.bodies[u.Username+" "+r.Method+" "+r.URL.Path] = string(body)
	count := func(s string) int { return strings.Count(s, "BEGIN:"+f.item) }
	answer := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch {
	case r.URL.Path == f.route && r.Method == http.MethodGet:
		if f.listStatus != 0 {
			http.Error(w, "boom", f.listStatus)
			return
		}
		list := []map[string]any{}
		for _, c := range f.by[u.Username] {
			list = append(list, map[string]any{"id": c.ID, "name": c.Name, "legacy": c.Legacy, "colour": c.Colour, "level": c.Level})
		}
		answer(http.StatusOK, map[string]any{f.key: list})
	case r.URL.Path == f.route && r.Method == http.MethodPost:
		var in struct{ Name, Colour string }
		_ = json.Unmarshal(body, &in)
		mine := 0
		for _, c := range f.by[u.Username] {
			if c.Level == "owner" {
				mine++
			}
		}
		switch {
		case mine >= f.cap:
			answer(http.StatusConflict, map[string]any{"error": map[string]any{"code": "calendar_too_many_calendars"}})
		case in.Name == "" || in.Colour == "bogus":
			answer(http.StatusUnprocessableEntity, map[string]any{"error": map[string]any{"code": "validation"}})
		default:
			f.next++
			c := &fakeCollection{ID: strconv.Itoa(f.next), Name: in.Name, Colour: in.Colour, Level: "owner", ICS: ics(f.item)}
			f.by[u.Username] = append(f.by[u.Username], c)
			answer(http.StatusCreated, map[string]any{"id": c.ID, "name": c.Name})
		}
	case r.URL.Path == "/export" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "text/calendar")
		if c := f.legacy(u.Username); c != nil {
			_, _ = w.Write([]byte(c.ICS))
		}
	case r.URL.Path == "/import/merge" || r.URL.Path == "/import/replace":
		c := f.legacy(u.Username)
		if c == nil {
			answer(http.StatusNotFound, map[string]any{"error": map[string]any{"code": "not_found"}})
			return
		}
		f.apply(c, strings.TrimPrefix(r.URL.Path, "/import/"), string(body))
		answer(http.StatusOK, map[string]any{"added": count(string(body)), "updated": 0, "unchanged": 0, "skipped": []any{}, "simplified": []any{}, "more": 0})
	default:
		m := collectionPath.FindStringSubmatch(r.URL.Path)
		var c *fakeCollection
		if m != nil {
			c = f.find(u.Username, m[1])
		}
		switch {
		case c == nil:
			answer(http.StatusNotFound, map[string]any{"error": map[string]any{"code": "not_found"}})
		case m[2] == "export":
			if c.ExportStatus != 0 {
				http.Error(w, "boom", c.ExportStatus)
				return
			}
			w.Header().Set("Content-Type", "text/calendar")
			_, _ = w.Write([]byte(c.ICS))
		case m[3] != "":
			f.apply(c, m[3], string(body))
			answer(http.StatusOK, map[string]any{"added": count(string(body)), "updated": 0, "unchanged": 0, "skipped": []any{}, "simplified": []any{}, "more": 0})
		case r.Method == http.MethodDelete:
			f.by[u.Username] = slices.DeleteFunc(f.by[u.Username], func(x *fakeCollection) bool { return x == c })
			w.WriteHeader(http.StatusNoContent)
		default:
			answer(http.StatusNotFound, map[string]any{"error": map[string]any{"code": "not_found"}})
		}
	}
}

// apply is an import into c: "replace" puts the file's items, "merge" adds
// the ones whose UID it does not have.
func (f *fakeCollections) apply(c *fakeCollection, mode, body string) {
	if mode == "replace" {
		c.ICS = body
		return
	}
	for _, line := range strings.Split(body, "\r\n") {
		if uid, ok := strings.CutPrefix(line, "UID:"); ok && !strings.Contains(c.ICS, "UID:"+uid+"\r\n") {
			c.ICS = strings.Replace(c.ICS, "END:VCALENDAR", "BEGIN:"+f.item+"\r\nUID:"+uid+"\r\nEND:"+f.item+"\r\nEND:VCALENDAR", 1)
		}
	}
}

// archiveAddons are the fake components of the archive tests: a Calendrier
// and Rappels with the 1.9.0 routes, and Notes with nothing.
type archiveAddons struct {
	fakeAddons
	cal, rem *fakeCollections
}

func newArchiveAddons() *archiveAddons {
	a := &archiveAddons{cal: newFakeCollections("/calendars", "calendars", "VEVENT"), rem: newFakeCollections("/lists", "lists", "VTODO")}
	a.fakeAddons = fakeAddons{
		states:   map[string]AddonState{"calendar": AddonRunning, "reminders": AddonRunning},
		handlers: map[string]http.Handler{"calendar": a.cal, "reminders": a.rem},
	}
	return a
}

// seedAlex gives alex a default calendar, two named ones, and a calendar
// that sam shares with him.
func (a *archiveAddons) seedAlex() {
	a.cal.put("alex",
		&fakeCollection{ID: "4471", Name: "", Legacy: true, Colour: "teal", ICS: ics("VEVENT", "a1", "a2")},
		&fakeCollection{ID: "123", Name: "Travail", Colour: "blue", ICS: ics("VEVENT", "t1")},
		&fakeCollection{ID: "900", Name: "Famille", Colour: "red", Level: "read", Owner: "sam", ICS: ics("VEVENT", "f1", "f2", "f3")})
	a.rem.put("alex", &fakeCollection{ID: "88", Legacy: true, Colour: "teal", ICS: ics("VTODO", "r1")})
}

func archiveOf(t *testing.T, f *filesTest, c *http.Cookie, opts ...reqOpt) (map[string]string, exportManifestJSON) {
	t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/account/export", nil, append([]reqOpt{withCookie(c)}, opts...)...)
	got := readZip(t, rec)
	var m exportManifestJSON
	if err := json.Unmarshal([]byte(got["orrby-export.json"]), &m); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	return got, m
}

// The archive of format 2: one file per calendar and list the person owns,
// none of the ones shared with them, named in the manifest.
func TestExportArchive190(t *testing.T) {
	addons := newArchiveAddons()
	addons.seedAlex()
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	got, m := archiveOf(t, f, f.alexC)
	if m.Format != 2 {
		t.Errorf("format = %d, want 2", m.Format)
	}
	want := "README.txt,calendar/,calendar/Calendar.ics,calendar/Travail.ics,files/,orrby-export.json,reminders/,reminders/Reminders.ics"
	if names := zipNames(got); names != want {
		t.Errorf("archive = %s\nwant %s", names, want)
	}
	if strings.Contains(zipNames(got), "Famille") || strings.Contains(got["calendar/Calendar.ics"], "f1") {
		t.Error("a calendar shared with the person is in their archive")
	}
	if got["calendar/Travail.ics"] != ics("VEVENT", "t1") || got["reminders/Reminders.ics"] != ics("VTODO", "r1") {
		t.Errorf("contents = %q", got)
	}
	wantCals := []exportCollectionJSON{
		{File: "calendar/Calendar.ics", ID: "4471", Name: "", Colour: "teal", Legacy: true, Items: 2},
		{File: "calendar/Travail.ics", ID: "123", Name: "Travail", Colour: "blue", Items: 1},
	}
	if !slices.Equal(m.Calendars, wantCals) {
		t.Errorf("calendars = %+v", m.Calendars)
	}
	if len(m.ReminderLists) != 1 || m.ReminderLists[0].File != "reminders/Reminders.ics" || m.ReminderLists[0].Items != 1 || !m.ReminderLists[0].Legacy {
		t.Errorf("reminder lists = %+v", m.ReminderLists)
	}
	for _, key := range []string{`"events": 2`, `"reminders": 1`, `"calendars": [`, `"reminderLists": [`} {
		if !strings.Contains(got["orrby-export.json"], key) {
			t.Errorf("manifest lacks %s:\n%s", key, got["orrby-export.json"])
		}
	}
	if m.Addons[1] != (exportAddonJSON{ID: "calendar", State: "exported", Path: "calendar/", Items: 3}) {
		t.Errorf("addons = %+v", m.Addons)
	}
	if !strings.Contains(got["README.txt"], "calendar/ ") || !strings.Contains(got["README.txt"], "one iCalendar file each") {
		t.Errorf("README = %q", got["README.txt"])
	}
	// Read as alex through the component's own routes, never the shared one.
	for _, c := range addons.cal.calls {
		if !strings.HasPrefix(c, "alex GET /calendars") || strings.Contains(c, "/900") {
			t.Errorf("calendar call %q", c)
		}
	}
	// In French the calendar never named takes the French name.
	got, _ = archiveOf(t, f, f.alexC, withHeader("Accept-Language", "fr-FR,fr;q=0.9"))
	if _, ok := got["calendar/Calendrier.ics"]; !ok {
		t.Errorf("archive = %s", zipNames(got))
	}
}

// File names: the forbidden characters, a name taken whatever its case, a
// long one, a calendar whose export fails (the others go on).
func TestExportArchive190Names(t *testing.T) {
	addons := newArchiveAddons()
	addons.cal.put("alex",
		&fakeCollection{Name: "Work", Legacy: true, ICS: ics("VEVENT", "1")},
		&fakeCollection{Name: "a/b\\c:d*e?f\"g<h>i|j\x01k", ICS: ics("VEVENT", "2")},
		&fakeCollection{Name: "WORK", ICS: ics("VEVENT", "3")},
		&fakeCollection{Name: " padded ", ICS: ics("VEVENT", "4")},
		&fakeCollection{Name: strings.Repeat("x", 150), ICS: ics("VEVENT", "5")},
		&fakeCollection{ID: "bad", Name: "Broken", ExportStatus: 500})
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	got, m := archiveOf(t, f, f.alexC)
	for _, name := range []string{"Work.ics", "WORK (2).ics", "a_b_c_d_e_f_g_h_i_j_k.ics", "padded.ics", strings.Repeat("x", 100) + ".ics"} {
		if _, ok := got["calendar/"+name]; !ok {
			t.Errorf("no calendar/%s in %s", name, zipNames(got))
		}
	}
	if len(m.Calendars) != 6 {
		t.Fatalf("calendars = %+v", m.Calendars)
	}
	last := m.Calendars[5]
	if last.State != "error" || last.Error != "http_500" || last.File != "" {
		t.Errorf("the calendar that failed = %+v", last)
	}
	if m.Addons[1].State != "exported" || m.Addons[1].Items != 5 {
		t.Errorf("calendar part = %+v", m.Addons[1])
	}
}

// archive190 builds an archive of format 2 from a manifest and its files.
func archive190(t *testing.T, manifest string, files map[string]string) []byte {
	t.Helper()
	items := []zipItem{{name: "orrby-export.json", body: manifest, method: zip.Deflate}}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		items = append(items, zipItem{name: n, body: files[n], method: zip.Deflate})
	}
	return buildZip(t, items)
}

func importTestWith(t *testing.T, addons *archiveAddons) *importTest {
	t.Helper()
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	ctx, cancel := contextWithCancel(t)
	done := make(chan struct{})
	go func() { f.srv.TaskWorker(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return &importTest{filesTest: f, addons: nil}
}

func partOf(rep importReportJSON, id string) importAddonJSON {
	for _, a := range rep.Addons {
		if a.ID == id {
			return a
		}
	}
	return importAddonJSON{}
}

// An archive of 1.8.0 (format 1: calendar.ics, reminders.ics) is still read:
// each file goes into the default calendar or list, and nothing is lost.
func TestImportArchive190Format1(t *testing.T) {
	for _, mode := range []string{importMerge, importReplace} {
		addons := newArchiveAddons()
		// A migrated account: its default calendar holds an event already.
		addons.cal.put("alex", &fakeCollection{ID: "4471", Legacy: true, ICS: ics("VEVENT", "old")},
			&fakeCollection{ID: "123", Name: "Travail", ICS: ics("VEVENT", "t1")})
		addons.rem.put("alex", &fakeCollection{ID: "88", Legacy: true, ICS: ics("VTODO")})
		it := importTestWith(t, addons)
		data := archive190(t, `{"format": 1, "username": "alex"}`, map[string]string{
			"calendar.ics": ics("VEVENT", "e1", "e2"), "reminders.ics": ics("VTODO", "r1")})
		rep := it.mustImport(it.alexC, it.archiveIn(it.alexSpace, "", "old.zip", data), mode)
		cal := partOf(rep, "calendar")
		if cal.State != "imported" || cal.Added != 2 {
			t.Errorf("%s: calendar part = %+v", mode, cal)
		}
		if rem := partOf(rep, "reminders"); rem.State != "imported" || rem.Added != 1 {
			t.Errorf("%s: reminders part = %+v", mode, rem)
		}
		def := addons.cal.find("alex", "4471")
		if !strings.Contains(def.ICS, "UID:e1") || !strings.Contains(def.ICS, "UID:e2") {
			t.Errorf("%s: default calendar = %q", mode, def.ICS)
		}
		if mode == importMerge && !strings.Contains(def.ICS, "UID:old") {
			t.Errorf("merge lost the event that was there: %q", def.ICS)
		}
		// Another calendar is never touched, nor deleted, by a format 1 file.
		if addons.cal.find("alex", "123") == nil || !strings.Contains(addons.cal.find("alex", "123").ICS, "UID:t1") {
			t.Errorf("%s: Travail changed", mode)
		}
		if !strings.Contains(strings.Join(addons.cal.calls, "|"), "alex POST /import/"+mode) {
			t.Errorf("%s: calls = %q", mode, addons.cal.calls)
		}
	}
}

// Format 2: merge finds a calendar by its id, then by its name (without the
// case), else makes one; a 51st calendar is refused for that one only.
func TestImportArchive190(t *testing.T) {
	manifest := `{"format": 2, "username": "alex",
	  "calendars": [
	    {"file": "calendar/Perso.ics", "id": "4471", "name": "Perso", "colour": "teal", "legacy": true, "events": 1},
	    {"file": "calendar/Travail.ics", "id": "999", "name": "TRAVAIL", "colour": "blue", "events": 1},
	    {"file": "calendar/Club.ics", "id": "777", "name": "Club", "colour": "red", "events": 1},
	    {"file": "calendar/Lost.ics", "id": "5", "name": "Lost", "state": "error", "error": "http_500", "events": 0}
	  ],
	  "reminderLists": [{"file": "reminders/Rappels.ics", "id": "88", "name": "", "colour": "teal", "legacy": true, "reminders": 1}]}`
	files := map[string]string{
		"calendar/Perso.ics": ics("VEVENT", "p1"), "calendar/Travail.ics": ics("VEVENT", "t2"), "calendar/Club.ics": ics("VEVENT", "c1"),
		"calendar/Stray.ics": ics("VEVENT", "s1"), "reminders/Rappels.ics": ics("VTODO", "r1"),
	}
	addons := newArchiveAddons()
	addons.cal.put("alex", &fakeCollection{ID: "4471", Name: "", Legacy: true, ICS: ics("VEVENT", "old")},
		&fakeCollection{ID: "123", Name: "Travail", ICS: ics("VEVENT", "t1")})
	addons.rem.put("alex", &fakeCollection{ID: "88", Legacy: true, ICS: ics("VTODO", "r0")})
	it := importTestWith(t, addons)
	rep := it.mustImport(it.alexC, it.archiveIn(it.alexSpace, "", "new.zip", archive190(t, manifest, files)), importMerge)

	cal := partOf(rep, "calendar")
	if cal.State != "imported" || cal.Added != 3 {
		t.Errorf("calendar part = %+v", cal)
	}
	// By id: the legacy 4471 got Perso's event though its name differs.
	if c := addons.cal.find("alex", "4471"); !strings.Contains(c.ICS, "UID:p1") || !strings.Contains(c.ICS, "UID:old") {
		t.Errorf("by id: %q", c.ICS)
	}
	// By name without the case: id 999 is unknown here, "Travail" is 123.
	if c := addons.cal.find("alex", "123"); !strings.Contains(c.ICS, "UID:t2") || !strings.Contains(c.ICS, "UID:t1") {
		t.Errorf("by name: %q", c.ICS)
	}
	// Neither: a new calendar, with its name and colour.
	if got := addons.cal.names("alex"); !slices.Equal(got, []string{"", "Travail", "Club"}) {
		t.Errorf("calendars = %q", got)
	}
	if rem := partOf(rep, "reminders"); rem.State != "imported" || rem.Added != 1 || !strings.Contains(addons.rem.find("alex", "88").ICS, "UID:r1") {
		t.Errorf("reminders part = %+v", rem)
	}
	// The one the exporter could not read is told, never made.
	if len(cal.Failed) != 1 || cal.Failed[0] != (importCollectionFail{Name: "Lost", Reason: "not_exported"}) {
		t.Errorf("failed = %+v", cal.Failed)
	}
	// A file the manifest does not name is left out and told.
	if !slices.Contains(rep.Files.skippedNames(), "calendar/Stray.ics") {
		t.Errorf("skipped = %+v", rep.Files.Skipped)
	}

	// The 51st calendar: refused for its own, the others come back.
	addons = newArchiveAddons()
	addons.cal.cap = 2
	addons.cal.put("alex", &fakeCollection{ID: "4471", Legacy: true, ICS: ics("VEVENT")})
	it = importTestWith(t, addons)
	rep = it.mustImport(it.alexC, it.archiveIn(it.alexSpace, "", "new.zip", archive190(t, manifest, files)), importMerge)
	cal = partOf(rep, "calendar")
	if cal.State != "imported" || len(cal.Failed) < 1 || cal.Failed[0].Reason != "too_many_calendars" {
		t.Errorf("over the cap: %+v", cal)
	}
	if got := addons.cal.names("alex"); len(got) != 2 {
		t.Errorf("calendars = %q, want the cap (2)", got)
	}
}

func (f importFilesJSON) skippedNames() []string {
	var out []string
	for _, s := range f.Skipped {
		out = append(out, s.Name)
	}
	return out
}

// Replace: the matched calendars are emptied then filled, the ones the
// archive lacks are deleted but the default one, which is emptied and kept.
func TestImportArchive190Replace(t *testing.T) {
	manifest := `{"format": 2, "username": "alex",
	  "calendars": [{"file": "calendar/Travail.ics", "id": "123", "name": "Travail", "colour": "blue", "events": 1}],
	  "reminderLists": []}`
	files := map[string]string{"calendar/Travail.ics": ics("VEVENT", "t2")}
	addons := newArchiveAddons()
	addons.cal.put("alex",
		&fakeCollection{ID: "4471", Legacy: true, ICS: ics("VEVENT", "old1", "old2")},
		&fakeCollection{ID: "123", Name: "Travail", ICS: ics("VEVENT", "t1")},
		&fakeCollection{ID: "124", Name: "Gone", ICS: ics("VEVENT", "g1")},
		&fakeCollection{ID: "900", Name: "Famille", Level: "edit", Owner: "sam", ICS: ics("VEVENT", "f1")})
	addons.rem.put("alex", &fakeCollection{ID: "88", Legacy: true, ICS: ics("VTODO", "r0")})
	it := importTestWith(t, addons)
	rep := it.mustImport(it.alexC, it.archiveIn(it.alexSpace, "", "new.zip", archive190(t, manifest, files)), importReplace)

	cal := partOf(rep, "calendar")
	if cal.State != "imported" || cal.Removed != 1 {
		t.Errorf("calendar part = %+v", cal)
	}
	if c := addons.cal.find("alex", "123"); c.ICS != ics("VEVENT", "t2") {
		t.Errorf("Travail = %q, want only the archive's event", c.ICS)
	}
	if addons.cal.find("alex", "124") != nil {
		t.Error("the calendar the archive lacks was kept")
	}
	if c := addons.cal.find("alex", "4471"); c == nil || strings.Contains(c.ICS, "UID:") {
		t.Errorf("the default calendar must stay, emptied: %+v", c)
	}
	if addons.cal.find("alex", "900") == nil {
		t.Error("a calendar shared with alex was deleted")
	}
	// The default list is not in the archive: emptied, kept.
	if c := addons.rem.find("alex", "88"); c == nil || strings.Contains(c.ICS, "UID:") {
		t.Errorf("the default list = %+v", c)
	}
}

// Export then import into another account: the same names, colours and
// contents, calendars shared with the first account left behind.
func TestArchive190RoundTrip(t *testing.T) {
	addons := newArchiveAddons()
	addons.seedAlex()
	it := importTestWith(t, addons)
	rec := it.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(it.alexC))
	wantStatus(t, rec, http.StatusOK)
	data := rec.Body.Bytes()

	samID := it.createUser(it.adminC, "sam", false)
	samC := sessionCookieOf(t, it.login("sam", userPassword, false))
	var samSpace int64
	if err := it.db.QueryRowContext(t.Context(), `SELECT id FROM spaces WHERE owner_id = ?`, samID).Scan(&samSpace); err != nil {
		t.Fatal(err)
	}
	// Sam has his own default calendar, never named.
	addons.cal.put("sam", &fakeCollection{ID: "55", Legacy: true, ICS: ics("VEVENT")})
	addons.rem.put("sam", &fakeCollection{ID: "56", Legacy: true, ICS: ics("VTODO")})
	rep := it.mustImport(samC, it.archiveIn(samSpace, "", "orrby-alex.zip", data), importMerge)
	if c := partOf(rep, "calendar"); c.State != "imported" || c.Added != 3 || len(c.Failed) != 0 {
		t.Errorf("calendar part = %+v", c)
	}
	if got := addons.cal.names("sam"); !slices.Equal(got, []string{"", "Travail"}) {
		t.Errorf("sam's calendars = %q", got)
	}
	if c := addons.cal.find("sam", "55"); !strings.Contains(c.ICS, "UID:a1") || !strings.Contains(c.ICS, "UID:a2") {
		t.Errorf("sam's default calendar = %q", c.ICS)
	}
	for _, c := range addons.cal.by["sam"] {
		if strings.Contains(c.ICS, "f1") {
			t.Errorf("a shared calendar's event came along: %q", c.ICS)
		}
		if c.Name == "Travail" && c.Colour != "blue" {
			t.Errorf("Travail's colour = %q", c.Colour)
		}
	}
	if c := addons.rem.find("sam", "56"); !strings.Contains(c.ICS, "UID:r1") {
		t.Errorf("sam's default list = %q", c.ICS)
	}
	_ = fmt.Sprint
}
