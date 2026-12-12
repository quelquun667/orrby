package api

import (
	"archive/zip"
	"bytes"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Inventory 15, 16 and 17: the archive "All my data" keeps the part of a
// component closed to the account (R6), the component's own export route
// answers 404, and the import of the archive tells that part not_added,
// while the other parts go on (R7).
func TestArchiveOfAClosedAddon(t *testing.T) {
	it := newImportTest(t)
	it.seedAlex()
	// notes (running) and reminders (in error): the administrator only.
	for _, id := range []string{"notes", "reminders"} {
		it.exec(`INSERT INTO addon_access (addon_id, updated_at) VALUES (?, 1)`, id)
		it.exec(`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES (?, 'user', ?)`, id, it.admin.ID)
	}

	// reminders runs for the export, so that the archive carries its part:
	// in error, the export leaves it out, and the import would tell
	// not_in_archive whatever its guard does.
	it.addons.states["reminders"] = AddonRunning
	it.addons.handlers["reminders"] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := RequestUser(r.Context())
		it.addons.mu.Lock()
		it.addons.calls = append(it.addons.calls, u.Username+" reminders "+r.Method+" "+r.URL.Path)
		it.addons.mu.Unlock()
		if r.URL.Path == "/lists" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"lists":[{"id":"1","name":"","legacy":true,"colour":"teal","level":"owner"}]}`))
			return
		}
		if r.URL.Path == "/lists/1/export" {
			w.Header().Set("Content-Type", "text/calendar")
			_, _ = w.Write([]byte("BEGIN:VCALENDAR\r\nBEGIN:VTODO\r\nUID:1@orrby\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"added": 1, "updated": 0, "unchanged": 0, "skipped": [], "more": 0}`))
	})

	export := it.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(it.alexC))
	wantStatus(t, export, http.StatusOK)
	data := export.Body.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if !slices.ContainsFunc(names, func(n string) bool { return strings.HasSuffix(n, "Work/Plan.md") }) {
		t.Errorf("the archive lost the part of the closed notes: %v", names)
	}
	if !slices.ContainsFunc(names, func(n string) bool { return strings.HasSuffix(n, "reminders/Reminders.ics") }) {
		t.Fatalf("the archive has no part of the reminders: %v", names)
	}
	wantError(t, it.do(http.MethodGet, "/api/v1/addons/notes/export", nil, withCookie(it.alexC)), http.StatusNotFound, "addon_not_found")

	arc := it.archiveIn(it.alexSpace, "", "orrby-alex.zip", data)
	// reminders is in error for the import, and closed to alex.
	it.addons.states["reminders"] = AddonInError
	it.addons.mu.Lock()
	it.addons.calls = nil
	it.addons.mu.Unlock()
	rep := it.mustImport(it.alexC, arc, importMerge)
	states := map[string]string{}
	for _, a := range rep.Addons {
		states[a.ID] = a.State + "/" + a.Reason
	}
	if states["notes"] != "not_added/" {
		t.Errorf("notes, closed: %q, want not_added", states["notes"])
	}
	if states["calendar"] != "error/import_over_limit" {
		t.Errorf("calendar, open: %q, want its own answer (error/import_over_limit)", states["calendar"])
	}
	if states["reminders"] != "not_added/" {
		t.Errorf("reminders, closed and in error: %q, want not_added (never addon_in_error)", states["reminders"])
	}
	if rep.Files.State != "done" {
		t.Errorf("the files did not go on: %+v", rep.Files)
	}
	it.addons.mu.Lock()
	calls := slices.Clone(it.addons.calls)
	it.addons.mu.Unlock()
	if slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "alex notes ") }) ||
		!slices.Contains(calls, "alex calendar POST /calendars/1/import/merge") {
		t.Errorf("the addons asked: %v, want calendar and not notes", calls)
	}

	// reminders closed, and in error or waiting for Tools (to the route, a
	// running addon): not_added, and never asked. Open (no rule, as on an
	// installation from 1.6.0): its own state, and asked when it runs.
	reminders := func(state AddonState) (string, bool) {
		t.Helper()
		it.addons.mu.Lock()
		it.addons.states["reminders"] = state
		it.addons.calls = nil
		it.addons.mu.Unlock()
		rep := it.mustImport(it.alexC, arc, importMerge)
		got := ""
		for _, a := range rep.Addons {
			if a.ID == "reminders" {
				got = a.State + "/" + a.Reason
			}
		}
		it.addons.mu.Lock()
		defer it.addons.mu.Unlock()
		return got, slices.Contains(it.addons.calls, "alex reminders POST /lists/1/import/merge")
	}
	for _, c := range []struct {
		name  string
		state AddonState
	}{{"in error", AddonInError}, {"waiting for Tools", AddonRunning}} {
		if got, asked := reminders(c.state); got != "not_added/" || asked {
			t.Errorf("reminders closed and %s: %q, asked %v; want not_added, not asked", c.name, got, asked)
		}
	}
	it.exec(`DELETE FROM addon_access WHERE addon_id = 'reminders'`)
	if got, asked := reminders(AddonInError); got != "error/addon_in_error" || asked {
		t.Errorf("reminders open and in error: %q, asked %v; want error/addon_in_error", got, asked)
	}
	if got, asked := reminders(AddonRunning); got == "not_added/" || !asked {
		t.Errorf("reminders open and running: %q, asked %v; want it asked", got, asked)
	}
}

// Inventory 10, the core's side: "Retry" on a task of a component closed
// to its owner answers as for a kind no addon registers; another account's
// task stays not found; opened again, Retry works.
func TestRetryOfAClosedAddonsTask(t *testing.T) {
	e := newEnv(t)
	root := e.setupAdmin()
	alexID := e.createUser(root, "alex", false)
	e.createUser(root, "sam", false)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))
	sam := sessionCookieOf(t, e.login("sam", userPassword, false))
	if err := e.srv.Tasks().Register(echoKind{verdicts: make(chan error, 1)}); err != nil {
		t.Fatal(err)
	}
	failed := func(kind string) string {
		t.Helper()
		e.exec(`INSERT INTO tasks (owner_id, kind, state, created_at, updated_at, finished_at) VALUES (?, ?, 'failed', 1, 1, 1)`, alexID, kind)
		var id int64
		if err := e.db.QueryRowContext(t.Context(), `SELECT max(id) FROM tasks`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return "/api/v1/tasks/" + strconv.FormatInt(id, 10) + "/retry"
	}
	mine, gone := failed("test.echo"), failed("gone.echo")
	// "test" closed to alex: a rule that lets the administrator only.
	e.exec(`INSERT INTO addon_access (addon_id, updated_at) VALUES ('test', 1)`)
	e.exec(`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES ('test', 'user', 1)`)

	closed := e.do(http.MethodPost, mine, nil, withCookie(alex))
	sameAnswer(t, "retry", closed, e.do(http.MethodPost, gone, nil, withCookie(alex)))
	wantError(t, closed, http.StatusConflict, "conflict")
	wantError(t, e.do(http.MethodPost, mine, nil, withCookie(sam)), http.StatusNotFound, "not_found")
	if n := e.count(`SELECT count(*) FROM tasks WHERE state = 'queued'`); n != 0 {
		t.Errorf("%d tasks queued again", n)
	}

	e.exec(`DELETE FROM addon_access WHERE addon_id = 'test'`)
	wantStatus(t, e.do(http.MethodPost, mine, nil, withCookie(alex)), http.StatusOK)
}
