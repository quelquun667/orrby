package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPersonalExportOf(t *testing.T) {
	for _, c := range []struct {
		audience, stored string
		has, want        bool
	}{
		{"personal", "", false, true},
		{"team", "", false, false},
		{"", "", false, true},
		{"team", "true", true, true},
		{"personal", "false", true, false},
		// A value that is neither falls back on the audience.
		{"team", "yes", true, false},
		{"personal", "", true, true},
	} {
		if got := personalExportOf(c.audience, c.stored, c.has); got != c.want {
			t.Errorf("personalExportOf(%q, %q, %v) = %v, want %v", c.audience, c.stored, c.has, got, c.want)
		}
	}
}

func TestAddonExportRefused(t *testing.T) {
	for _, c := range []struct {
		rest string
		on   bool
		want bool
	}{
		{"/export", false, true},
		{"/export/", false, true},
		{"/export", true, false},
		{"/import/merge", false, false},
		{"/import/replace", false, false},
		{"/exports", false, false},
		{"/items/export", false, false},
		{"", false, false},
	} {
		if got := addonExportRefused(c.rest, c.on); got != c.want {
			t.Errorf("addonExportRefused(%q, %v) = %v, want %v", c.rest, c.on, got, c.want)
		}
	}
}

func TestExportEntryName(t *testing.T) {
	for _, c := range []struct {
		name, want string
		ok         bool
	}{
		{"Inbox.md", "notes/Inbox.md", true},
		{"Work/", "notes/Work/", true},
		{"Work/Plan.md", "notes/Work/Plan.md", true},
		{"../evil.md", "", false},
		{"Work/../../evil.md", "", false},
		{"/etc/passwd", "", false},
		{"a\\b.md", "", false},
		{"./a.md", "", false},
		{"", "", false},
		// Only zipPathSafe sees these: path.Clean keeps them as they are.
		{"a\x01b.md", "", false},
		{"Work/\x1b[31m.md", "", false},
		{"bad\xff.md", "", false},
		{"bad\xc3/x.md", "", false},
	} {
		got, ok := exportEntryName("notes/", c.name)
		if got != c.want || ok != c.ok {
			t.Errorf("exportEntryName(%q) = %q, %v; want %q, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// exportAddons are fake addons for the archive: who called each, and what
// each answers.
type exportAddons struct {
	fakeAddons
	mu      sync.Mutex
	callers []string
}

func (a *exportAddons) record(r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	u, _ := RequestUser(r.Context())
	a.callers = append(a.callers, u.Username+" "+r.Method+" "+r.URL.Path)
}

func newExportAddons(t *testing.T, calendarStatus int) *exportAddons {
	t.Helper()
	a := &exportAddons{}
	var notesZip bytes.Buffer
	zw := zip.NewWriter(&notesZip)
	for _, f := range []struct{ name, body string }{
		{"Work/", ""}, {"Work/Plan.md", "# Plan"}, {"Inbox.md", "inbox"}, {"../evil.md", "evil"},
	} {
		w, err := zw.Create(f.name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(f.body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	notes := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.record(r)
		u, _ := RequestUser(r.Context())
		if r.URL.Path == "/export" {
			w.Header().Set("Content-Type", "application/zip")
			if u.Username != "alex" {
				// Another account's notes: an empty export.
				var empty bytes.Buffer
				_ = zip.NewWriter(&empty).Close()
				_, _ = w.Write(empty.Bytes())
				return
			}
			_, _ = w.Write(notesZip.Bytes())
			return
		}
		w.WriteHeader(http.StatusTeapot)
	})
	calendar := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.record(r)
		if calendarStatus != http.StatusOK {
			http.Error(w, "boom", calendarStatus)
			return
		}
		if r.URL.Path == "/calendars" {
			oneCalendar(w)
			return
		}
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		_, _ = w.Write([]byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:1@orrby\r\nEND:VEVENT\r\n" +
			"BEGIN:VEVENT\r\nUID:2@orrby\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"))
	})
	a.fakeAddons = fakeAddons{
		states:   map[string]AddonState{"notes": AddonRunning, "calendar": AddonRunning, "reminders": AddonInError},
		handlers: map[string]http.Handler{"notes": notes, "calendar": calendar},
	}
	return a
}

// oneCalendar answers GET /calendars with the person's default calendar.
func oneCalendar(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"calendars":[{"id":"1","name":"","legacy":true,"colour":"teal","level":"owner"}]}`))
}

// calendarExportOnly serves the listing of oneCalendar, and h for the
// export of that calendar.
func calendarExportOnly(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/calendars" {
			oneCalendar(w)
			return
		}
		h(w, r)
	})
}

// exportOf reads GET /account/export as c: its entries and the manifest.
func exportOf(t *testing.T, f *filesTest, c *http.Cookie) (map[string]string, exportManifestJSON) {
	t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(c))
	got := readZip(t, rec)
	var m exportManifestJSON
	if err := json.Unmarshal([]byte(got["orrby-export.json"]), &m); err != nil {
		t.Fatalf("manifest: %v in %q", err, got["orrby-export.json"])
	}
	if !strings.Contains(got["README.txt"], "import this") {
		t.Errorf("README.txt = %q", got["README.txt"])
	}
	return got, m
}

// The switch: on for a home server, off for a team while it is never
// written; an administrator changes it (audited), nobody else; GET
// /auth/me says it to everyone.
func TestAdminSettingsPersonalExport(t *testing.T) {
	f := newFilesTest(t)
	const path = "/api/v1/admin/settings"
	get := func() bool {
		rec := f.do(http.MethodGet, path, nil, withCookie(f.adminC))
		wantStatus(t, rec, http.StatusOK)
		return decodeAs[adminSettingsJSON](t, rec).PersonalExport
	}
	canExport := func(c *http.Cookie) bool {
		rec := f.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(c))
		wantStatus(t, rec, http.StatusOK)
		return decodeAs[meJSON](t, rec).CanExport
	}

	if !get() || !canExport(f.alexC) || !canExport(f.adminC) {
		t.Error("personal audience: exports should be on")
	}
	f.exec(`UPDATE settings SET value = 'team' WHERE key = 'audience'`)
	if get() || canExport(f.alexC) || canExport(f.adminC) {
		t.Error("team audience: exports should be off")
	}

	rec := f.do(http.MethodPatch, path, map[string]any{"personalExport": true}, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusForbidden)
	if get() {
		t.Error("a non-admin turned exports on")
	}

	rec = f.do(http.MethodPatch, path, map[string]any{"personalExport": true}, withCookie(f.adminC))
	wantStatus(t, rec, http.StatusOK)
	if !decodeAs[adminSettingsJSON](t, rec).PersonalExport || !get() || !canExport(f.alexC) {
		t.Error("after PATCH true: exports should be on")
	}
	if n := f.count(`SELECT count(*) FROM audit_log WHERE target_id = ?`, settingPersonalExport); n != 1 {
		t.Errorf("audit rows for the switch = %d, want 1", n)
	}
	rec = f.do(http.MethodPatch, path, map[string]any{"personalExport": false}, withCookie(f.adminC))
	wantStatus(t, rec, http.StatusOK)
	if get() || canExport(f.alexC) {
		t.Error("after PATCH false: exports should be off")
	}

	for _, bad := range []any{"yes", 1, nil} {
		rec := f.do(http.MethodPatch, path, map[string]any{"personalExport": bad}, withCookie(f.adminC))
		d := wantError(t, rec, http.StatusUnprocessableEntity, "validation")
		if d.Fields["personalExport"] != "invalid" {
			t.Errorf("personalExport %v: fields = %v", bad, d.Fields)
		}
	}
}

// The web app reads the raw keys: a renamed Go field would pass the typed
// tests above, so the keys and their JSON type are pinned here.
func TestPersonalExportRawKeys(t *testing.T) {
	f := newFilesTest(t)
	check := func(path, key string) {
		rec := f.do(http.MethodGet, path, nil, withCookie(f.adminC))
		wantStatus(t, rec, http.StatusOK)
		var raw map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if _, ok := raw[key].(bool); !ok {
			t.Errorf("%s: %q = %v (%T), want a boolean", path, key, raw[key], raw[key])
		}
	}
	check("/api/v1/auth/me", "canExport")
	check("/api/v1/admin/settings", "personalExport")
}

// Off, the archive and the addons' exports are refused (the addon is not
// even called), for an administrator too; the imports still reach the addon.
func TestAccountExportOff(t *testing.T) {
	addons := newExportAddons(t, http.StatusOK)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	rec := f.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"personalExport": false}, withCookie(f.adminC))
	wantStatus(t, rec, http.StatusOK)

	for _, c := range []*http.Cookie{f.alexC, f.adminC} {
		d := wantError(t, f.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(c)), http.StatusForbidden, "export_disabled")
		if !strings.Contains(d.Message, "one by one") {
			t.Errorf("message = %q: it should say what the switch does not stop", d.Message)
		}
		for _, p := range []string{"/api/v1/addons/notes/export", "/api/v1/addons/notes/export/", "/api/v1/addons/calendar/export"} {
			wantError(t, f.do(http.MethodGet, p, nil, withCookie(c)), http.StatusForbidden, "export_disabled")
		}
	}
	if len(addons.callers) != 0 {
		t.Errorf("the addons were called: %v", addons.callers)
	}
	rec = f.do(http.MethodPost, "/api/v1/addons/notes/import/merge", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusTeapot)

	// On again: the addon's export answers.
	rec = f.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"personalExport": true}, withCookie(f.adminC))
	wantStatus(t, rec, http.StatusOK)
	wantStatus(t, f.do(http.MethodGet, "/api/v1/addons/calendar/export", nil, withCookie(f.alexC)), http.StatusOK)
}

func TestAccountExportContent(t *testing.T) {
	addons := newExportAddons(t, http.StatusOK)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addFile("a", f.alexSpace, "docs", "a.txt", "alpha")
	f.addNode("empty", f.alexSpace, "docs", "Empty", true)
	f.addNode("sub", f.alexSpace, "docs", "Sub", true)
	f.addFile("b", f.alexSpace, "sub", "b.txt", "beta")
	f.addFile("top", f.alexSpace, "", "top.txt", "top")
	f.addFile("gone", f.alexSpace, "", "trashed.txt", "trash")
	f.addNode("oldDir", f.alexSpace, "docs", "Old", true)
	f.addFile("oldf", f.alexSpace, "oldDir", "old.txt", "old")
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id IN ('gone', 'oldDir', 'oldf')`)
	// A team space alex reads: not in the archive.
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, f.alex.ID)
	f.addFile("plan", 200, "", "team-plan.txt", "team")
	// The admin's own file.
	f.addFile("adm", f.adminSpace, "", "admin-only.txt", "secret")

	rec := f.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(f.alexC))
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `"orrby-alex-`) || !strings.Contains(cd, `.zip"`) {
		t.Errorf("Content-Disposition = %q", cd)
	}
	got, m := exportOf(t, f, f.alexC)
	want := "README.txt,calendar/,calendar/Calendar.ics,files/,files/Docs/,files/Docs/Empty/,files/Docs/Sub/,files/Docs/Sub/b.txt,files/Docs/a.txt," +
		"files/top.txt,notes/,notes/Inbox.md,notes/Work/,notes/Work/Plan.md,orrby-export.json"
	if zipNames(got) != want {
		t.Errorf("alex's archive = %s\nwant %s", zipNames(got), want)
	}
	if got["files/Docs/a.txt"] != "alpha" || got["notes/Work/Plan.md"] != "# Plan" || !strings.Contains(got["calendar/Calendar.ics"], "UID:2@orrby") {
		t.Errorf("contents = %v", got)
	}
	for _, never := range []string{"trashed", "old.txt", "team-plan", "admin-only", "evil"} {
		if strings.Contains(zipNames(got), never) {
			t.Errorf("%q is in alex's archive", never)
		}
	}
	if m.Format != 2 || m.Username != "alex" || m.CreatedAt == "" ||
		m.Files != (exportFilesJSON{Path: "files/", PersonalSpace: true, Files: 3, Folders: 3, Bytes: 12}) {
		t.Errorf("manifest = %+v", m)
	}
	wantAddons := []exportAddonJSON{
		{ID: "notes", State: "exported", Path: "notes/", Items: 2},
		{ID: "calendar", State: "exported", Path: "calendar/", Items: 2},
		{ID: "reminders", State: "error", Error: "addon_in_error"},
	}
	if len(m.Addons) != len(wantAddons) {
		t.Fatalf("manifest addons = %+v", m.Addons)
	}
	for i := range wantAddons {
		if m.Addons[i] != wantAddons[i] {
			t.Errorf("manifest addon %d = %+v, want %+v", i, m.Addons[i], wantAddons[i])
		}
	}
	// Each addon was asked as alex, for its export only.
	for _, c := range addons.callers {
		if !strings.HasPrefix(c, "alex GET /export") && !strings.HasPrefix(c, "alex GET /calendars") {
			t.Errorf("addon call %q", c)
		}
	}

	// Another account sees only its own: none of alex's files nor notes.
	addons.callers = nil
	got, m = exportOf(t, f, f.adminC)
	if names := zipNames(got); names != "README.txt,calendar/,calendar/Calendar.ics,files/,files/admin-only.txt,notes/,orrby-export.json" {
		t.Errorf("admin's archive = %s", names)
	}
	if m.Username != "admin" || m.Files.Files != 1 || m.Addons[0].Items != 0 {
		t.Errorf("admin's manifest = %+v", m)
	}
	for _, c := range addons.callers {
		if !strings.HasPrefix(c, "admin GET /export") && !strings.HasPrefix(c, "admin GET /calendars") {
			t.Errorf("addon call %q", c)
		}
	}

	// One export at a time per person.
	if !f.srv.exports.take(f.alex.ID) {
		t.Fatal("take")
	}
	wantError(t, f.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(f.alexC)), http.StatusConflict, "export_running")
	wantStatus(t, f.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(f.adminC)), http.StatusOK)
	f.srv.exports.release(f.alex.ID)
}

// An addon that fails, or that is not added, is told in the manifest; the
// archive is whole.
func TestAccountExportAddonFails(t *testing.T) {
	addons := newExportAddons(t, http.StatusInternalServerError)
	delete(addons.states, "notes")
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	f.addFile("top", f.alexSpace, "", "top.txt", "top")
	got, m := exportOf(t, f, f.alexC)
	if names := zipNames(got); names != "README.txt,files/,files/top.txt,orrby-export.json" {
		t.Errorf("archive = %s", names)
	}
	want := []exportAddonJSON{
		{ID: "notes", State: "not_added"},
		{ID: "calendar", State: "error", Error: "http_500"},
		{ID: "reminders", State: "error", Error: "addon_in_error"},
	}
	for i := range want {
		if i >= len(m.Addons) || m.Addons[i] != want[i] {
			t.Errorf("manifest addons = %+v, want %+v", m.Addons, want)
			break
		}
	}

	// An addon over the bound of one export.
	old := maxAddonExport
	maxAddonExport = 10
	t.Cleanup(func() { maxAddonExport = old })
	addons.handlers["calendar"] = calendarExportOnly(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 11)))
	})
	_, m = exportOf(t, f, f.alexC)
	// One calendar over the bound is told on its own row; the part stays.
	if len(m.Calendars) != 1 || m.Calendars[0].State != "error" || m.Calendars[0].Error != "too_large" {
		t.Errorf("calendar over the bound = %+v", m.Calendars)
	}
}

// An addon's zip entry is copied under its checked name with a header of
// the core's own: no Extra field of the addon's (an Info-ZIP Unicode Path,
// 0x7075, naming "../evil.md", would be read first by some unzip tools),
// and an entry of an unknown method is left out.
func TestAccountExportAddonHeaders(t *testing.T) {
	addons := newExportAddons(t, http.StatusOK)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	evil := []byte("../evil.md")
	planDate := time.Date(2026, 12, 4, 9, 30, 0, 0, time.UTC)
	extra := append([]byte{0x75, 0x70, 15, 0, 1, 0, 0, 0, 0}, evil...) // 15: version, CRC and the 10 bytes of the name
	for _, h := range []*zip.FileHeader{
		{Name: "Plan.md", Method: zip.Deflate, Extra: extra, Modified: planDate},
		{Name: "Odd.md", Method: 99},
	} {
		var w io.Writer
		var err error
		if h.Method == 99 {
			w, err = zw.CreateRaw(h)
		} else {
			w, err = zw.CreateHeader(h)
		}
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("# Plan"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	addons.handlers["notes"] = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(buf.Bytes())
	})
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	rec := f.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var seen bool
	for _, e := range zr.File {
		switch e.Name {
		case "notes/Odd.md":
			t.Error("an entry of an unknown method was copied")
		case "notes/Plan.md":
			seen = true
			if bytes.Contains(e.Extra, []byte{0x75, 0x70}) || bytes.Contains(e.Extra, evil) {
				t.Errorf("the addon's Extra was copied: %x", e.Extra)
			}
			// The note keeps its date: a raw copy that drops it reads 1980.
			if !e.Modified.Equal(planDate) {
				t.Errorf("notes/Plan.md dated %v, want %v", e.Modified, planDate)
			}
			rc, err := e.Open()
			if err != nil {
				t.Fatal(err)
			}
			if b, _ := io.ReadAll(rc); string(b) != "# Plan" {
				t.Errorf("notes/Plan.md = %q", b)
			}
		}
	}
	if !seen {
		t.Error("notes/Plan.md is not in the archive")
	}
}

// A space over the bounds of one zip: 422 zip_too_large before the first
// byte, with a message of the export's own (nothing to choose fewer of).
func TestAccountExportTooLarge(t *testing.T) {
	f := newFilesTest(t, func(o *Options) { o.Addons = newExportAddons(t, http.StatusOK) })
	for _, id := range []string{"a", "b", "c"} {
		f.addFile(id, f.alexSpace, "", id+".txt", id)
	}
	old := defaultZipLimits
	defaultZipLimits.Entries = 2
	t.Cleanup(func() { defaultZipLimits = old })
	d := wantError(t, f.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(f.alexC)),
		http.StatusUnprocessableEntity, "zip_too_large")
	if !strings.HasPrefix(d.Message, "Your space has too many items to export in one archive: at most 50000 items and 100 GB.") {
		t.Errorf("message = %q", d.Message)
	}
	// POST /zip keeps its own.
	d = wantError(t, f.zipAsk(f.alexC, "a", "b", "c"), http.StatusUnprocessableEntity, "zip_too_large")
	if !strings.HasPrefix(d.Message, "This selection") {
		t.Errorf("POST /zip message = %q", d.Message)
	}
}

// Each archive sent writes one line to the audit log: who, and how many
// items; no name nor content of it. A refused export writes none.
func TestAccountExportAudited(t *testing.T) {
	f := newFilesTest(t, func(o *Options) { o.Addons = newExportAddons(t, http.StatusOK) })
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addFile("a", f.alexSpace, "docs", "secret-name.txt", "alpha")
	exportOf(t, f, f.alexC)
	const q = `SELECT count(*) FROM audit_log WHERE action = 'account.export'`
	if n := f.count(q+` AND actor_id = ? AND target_id = ?`, f.alex.ID, strconv.FormatInt(f.alex.ID, 10)); n != 1 {
		t.Fatalf("account.export lines of alex = %d, want 1", n)
	}
	var details string
	if err := f.db.QueryRowContext(t.Context(), `SELECT details FROM audit_log WHERE action = 'account.export'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	var got map[string]float64
	if err := json.Unmarshal([]byte(details), &got); err != nil {
		t.Fatalf("details %q: %v", details, err)
	}
	if got["files"] != 1 || got["folders"] != 1 || got["bytes"] != 5 || got["addons"] != 2 || got["items"] != 4 {
		t.Errorf("details = %s", details)
	}
	if strings.Contains(details, "secret-name") || strings.Contains(details, "Plan") {
		t.Errorf("a name in the log: %s", details)
	}
	f.srv.exports.take(f.alex.ID)
	wantStatus(t, f.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(f.alexC)), http.StatusConflict)
	f.srv.exports.release(f.alex.ID)
	if n := f.count(q); n != 1 {
		t.Errorf("account.export lines after a refusal = %d, want 1", n)
	}
}

// At most maxAccountExports exports at once on the server, whoever asks:
// one more is answered 503 busy, as a zip without a slot.
func TestAccountExportServerSlots(t *testing.T) {
	f := newFilesTest(t, func(o *Options) { o.Addons = newExportAddons(t, http.StatusOK) })
	for range maxAccountExports {
		if !f.srv.exports.takeSlot() {
			t.Fatal("takeSlot")
		}
	}
	for _, c := range []*http.Cookie{f.alexC, f.adminC} {
		rec := f.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(c))
		wantError(t, rec, http.StatusServiceUnavailable, "busy")
		if rec.Header().Get("Retry-After") == "" {
			t.Error("busy without Retry-After")
		}
	}
	// The per-person lock was given back with the refusal, and each archive
	// gives its server slot back.
	f.srv.exports.releaseSlot()
	wantStatus(t, f.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(f.alexC)), http.StatusOK)
	wantStatus(t, f.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(f.adminC)), http.StatusOK)
	f.srv.exports.releaseSlot()
}

// Without the uploads' margin free on the disk of the data, no addon's
// export is spooled: each is told in the manifest, and the archive is whole.
func TestAccountExportNoRoom(t *testing.T) {
	f := newFilesTest(t, func(o *Options) { o.Addons = newExportAddons(t, http.StatusOK) })
	f.addFile("top", f.alexSpace, "", "top.txt", "top")
	f.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin - 1, nil }
	got, m := exportOf(t, f, f.alexC)
	if names := zipNames(got); names != "README.txt,calendar/,files/,files/top.txt,orrby-export.json" {
		t.Errorf("archive = %s", names)
	}
	want := []exportAddonJSON{
		{ID: "notes", State: "error", Error: "no_room"},
		{ID: "calendar", State: "exported", Path: "calendar/"},
		{ID: "reminders", State: "error", Error: "addon_in_error"},
	}
	if len(m.Calendars) != 1 || m.Calendars[0].Error != "no_room" {
		t.Errorf("calendars = %+v", m.Calendars)
	}
	for i := range want {
		if i >= len(m.Addons) || m.Addons[i] != want[i] {
			t.Fatalf("manifest addons = %+v, want %+v", m.Addons, want)
		}
	}
	// With the margin free, the addons are back.
	f.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 1<<20, nil }
	if _, m = exportOf(t, f, f.alexC); m.Addons[0].State != "exported" || m.Addons[1].State != "exported" {
		t.Errorf("with room: %+v", m.Addons)
	}
}

// The room is checked all along the copy of an addon's export, not only
// before it: when the disk fills while it is copied, the addon is told
// no_room in the manifest, and the archive is whole. After each check at
// most one chunk (spoolChunk) is written, and never past the margin.
func TestAccountExportNoRoomWhileCopying(t *testing.T) {
	addons := newExportAddons(t, http.StatusOK)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	f.addFile("top", f.alexSpace, "", "top.txt", "top")
	old := spoolChunk
	spoolChunk = 4 << 10
	t.Cleanup(func() { spoolChunk = old })
	addons.handlers["calendar"] = calendarExportOnly(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("BEGIN:VEVENT\r\n" + strings.Repeat("x", 10<<10)))
	})
	var calls int
	f.srv.uploads.freeSpace = func(string) (uint64, error) {
		calls++
		// The margin for the first chunk and room for the second, then the
		// disk is full: the third chunk does not fit.
		if calls <= 2 {
			return uploadDiskMargin + 1<<20, nil
		}
		return uploadDiskMargin + 100, nil
	}
	got, m := exportOf(t, f, f.alexC)
	if got["files/top.txt"] != "top" || got["orrby-export.json"] == "" {
		t.Errorf("archive = %s", zipNames(got))
	}
	if len(m.Calendars) != 1 || m.Calendars[0].State != "error" || m.Calendars[0].Error != "no_room" {
		t.Errorf("calendar on a disk that fills = %+v", m.Calendars)
	}
	if m.Addons[0].State != "exported" {
		t.Errorf("notes = %+v", m.Addons[0])
	}
}

// The names of an addon's zip go through the rules of the rest of the
// archive: Windows' device names, a dot at the end, full-width characters,
// and two names that differ by their case only.
func TestAccountExportNotesNames(t *testing.T) {
	addons := newExportAddons(t, http.StatusOK)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	var z bytes.Buffer
	zw := zip.NewWriter(&z)
	for _, name := range []string{"CON.md", "Work./", "Work./a.md", "A.md", "a.md", "aux/Plan.md", "x／y.md", "end."} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(name))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	addons.handlers["notes"] = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(z.Bytes())
	})
	got, _ := exportOf(t, f, f.alexC)
	want := "README.txt,calendar/,calendar/Calendar.ics,files/,notes/,notes/A.md,notes/Work_/,notes/Work_/a.md,notes/_CON.md,notes/_aux/Plan.md," +
		"notes/a (2).md,notes/end_,notes/x_y.md,orrby-export.json"
	if names := zipNames(got); names != want {
		t.Errorf("archive = %s\nwant      %s", names, want)
	}
}

// goneWriter is a client that stops reading: every write fails, and gone
// (when set) ends the request's context first, as a closed connection does.
type goneWriter struct {
	*httptest.ResponseRecorder
	gone context.CancelFunc
}

func (g goneWriter) Write([]byte) (int, error) {
	if g.gone != nil {
		g.gone()
	}
	return 0, errors.New("client gone")
}

// An archive that does not reach its end leaves its line in the audit log
// all the same, with how it ended: done (whole), cancelled (the client
// left), failed (a write failed).
func TestAccountExportAuditedWhenCut(t *testing.T) {
	f := newFilesTest(t, func(o *Options) { o.Addons = newExportAddons(t, http.StatusOK) })
	f.addFile("top", f.alexSpace, "", "top.txt", "top")
	stateOf := func() string {
		var details string
		if err := f.db.QueryRowContext(t.Context(), `SELECT details FROM audit_log WHERE action = 'account.export' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(details), &got); err != nil {
			t.Fatalf("details %q: %v", details, err)
		}
		s, _ := got["reason"].(string)
		return s
	}
	exportOf(t, f, f.alexC)
	if s := stateOf(); s != "" {
		t.Errorf("whole archive: reason = %q, want none", s)
	}
	for _, c := range []struct {
		name string
		gone bool
		want string
	}{{"client left", true, "cancelled"}, {"write failed", false, "failed"}} {
		ctx, cancel := context.WithCancel(t.Context())
		g := goneWriter{ResponseRecorder: httptest.NewRecorder()}
		if c.gone {
			g.gone = cancel
		}
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/account/export", nil)
		r.AddCookie(f.alexC)
		func() {
			defer func() {
				if v := recover(); !isAbort(v) {
					t.Errorf("%s: panic = %v, want http.ErrAbortHandler", c.name, v)
				}
			}()
			f.h.ServeHTTP(g, r)
		}()
		cancel()
		if s := stateOf(); s != c.want {
			t.Errorf("%s: reason = %q, want %q", c.name, s, c.want)
		}
	}
	if n := f.count(`SELECT count(*) FROM audit_log WHERE action = 'account.export'`); n != 3 {
		t.Errorf("account.export lines = %d, want 3", n)
	}
}

// Without a session: 401; with an API token: refused like the whole
// /account area.
// While exports are off, an API token gets no addon export either.
func TestAccountExportNeedsASession(t *testing.T) {
	addons := newExportAddons(t, http.StatusOK)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	wantStatus(t, f.do(http.MethodGet, "/api/v1/account/export", nil), http.StatusUnauthorized)
	tok := f.newToken(f.alexC, "read")
	rec := f.do(http.MethodGet, "/api/v1/account/export", nil, bearer(tok.Secret))
	if rec.Code != http.StatusForbidden || rec.Header().Get("Content-Type") == "application/zip" {
		t.Errorf("with a token: %d %s", rec.Code, rec.Body.String())
	}
	archive := decodeAs[errorBody](t, rec)
	// An addon's export is refused to a token as the archive is, exports on
	// or off; its other routes still answer it.
	for _, on := range []bool{true, false} {
		rec = f.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"personalExport": on}, withCookie(f.adminC))
		wantStatus(t, rec, http.StatusOK)
		for _, p := range []string{"/api/v1/addons/calendar/export", "/api/v1/addons/notes/export/"} {
			d := wantError(t, f.do(http.MethodGet, p, nil, bearer(tok.Secret)), http.StatusForbidden, archive.Error.Code)
			if d.Message != archive.Error.Message {
				t.Errorf("%s with a token: %q, the archive says %q", p, d.Message, archive.Error.Message)
			}
		}
	}
	if len(addons.callers) != 0 {
		t.Errorf("the addons were called: %v", addons.callers)
	}
	wantStatus(t, f.do(http.MethodGet, "/api/v1/addons/notes/other", nil, bearer(tok.Secret)), http.StatusTeapot)
}

// isAbort reports whether v, a recovered panic, is http.ErrAbortHandler.
func isAbort(v any) bool {
	err, _ := v.(error)
	return errors.Is(err, http.ErrAbortHandler)
}
