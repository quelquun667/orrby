package addonhost

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/calendar"
	"github.com/quelquun667/orrby/internal/addons/reminders"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/storage"
)

// archiveEnv is the real server with the real Calendar and Reminders, alex
// and sam signed in, and the task worker running (the archive's import is
// a task).
type archiveEnv struct {
	*adminEnv
	blobs     storage.Storage
	alex, sam []*http.Cookie
}

func newArchiveEnv(t *testing.T) *archiveEnv {
	t.Helper()
	e := &adminEnv{t: t, db: testDB(t), backups: t.TempDir(), logs: &syncBuffer{}}
	markAdded(t, e.db, "calendar", "reminders")
	sched := scheduler.New(scheduler.Options{MinBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	e.reg = New(Options{DB: e.db, Logger: slog.New(slog.DiscardHandler), Addons: []addon.Addon{calendar.New(), reminders.New()},
		Scheduler: sched, StartTimeout: 2 * time.Second, BackupDir: e.backups, DrainTimeout: time.Second})
	t.Cleanup(func() {
		e.reg.Stop()
		_ = sched.Stop(context.Background())
	})
	blobs, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{
		Logger: slog.New(slog.DiscardHandler), DB: e.db, MountsDir: t.TempDir(),
		PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, Storage: blobs,
		UploadDir: t.TempDir(), Addons: e.reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.reg.Boot(t.Context(), srv); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { srv.TaskWorker(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	e.h = srv.Handler(fstest.MapFS{"200.html": {Data: []byte("<!doctype html>")}})
	rec := e.do(http.MethodPost, "/api/v1/setup", `{"admin":{"username":"admin","password":"owner-pass-first-1"},
		"audience":"personal","storage":{"mode":"managed","backend":"local","mounts":[]}}`, nil,
		"X-Setup-Code", srv.SetupCode())
	e.want(rec, http.StatusCreated)
	e.admin = rec.Result().Cookies()
	ae := &archiveEnv{adminEnv: e, blobs: blobs}
	for _, name := range []string{"alex", "sam"} {
		e.want(e.do(http.MethodPost, "/api/v1/admin/users",
			`{"username":"`+name+`","password":"user-password-1","isAdmin":false}`, e.admin), http.StatusCreated)
		rec = e.do(http.MethodPost, "/api/v1/auth/login", `{"username":"`+name+`","password":"user-password-1","remember":false}`, nil)
		e.want(rec, http.StatusOK)
		if name == "alex" {
			ae.alex = rec.Result().Cookies()
		} else {
			ae.sam = rec.Result().Cookies()
		}
	}
	return ae
}

// json sends a request and decodes its JSON answer into out (nil: none),
// checking its status.
func (e *archiveEnv) json(c []*http.Cookie, method, target, body string, status int, out any) {
	e.t.Helper()
	rec := e.do(method, target, body, c, "Content-Type", "application/json")
	if rec.Code != status {
		e.t.Fatalf("%s %s: %d %s, want %d", method, target, rec.Code, rec.Body, status)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %v in %s", method, target, err, rec.Body)
		}
	}
}

// collection is one calendar or list of GET /calendars or GET /lists.
type collection struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Colour string `json:"colour"`
	Level  string `json:"level"`
	Legacy bool   `json:"legacy"`
}

func (e *archiveEnv) calendars(c []*http.Cookie) []collection {
	var out struct {
		Calendars *[]collection `json:"calendars"`
	}
	e.json(c, http.MethodGet, "/api/v1/addons/calendar/calendars", "", http.StatusOK, &out)
	if out.Calendars == nil {
		e.t.Fatal(`GET /calendars has no "calendars"`)
	}
	return *out.Calendars
}

func (e *archiveEnv) lists(c []*http.Cookie) []collection {
	var out struct {
		Lists *[]collection `json:"lists"`
	}
	e.json(c, http.MethodGet, "/api/v1/addons/reminders/lists", "", http.StatusOK, &out)
	if out.Lists == nil {
		e.t.Fatal(`GET /lists has no "lists"`)
	}
	return *out.Lists
}

func named(cs []collection, name string) collection {
	for _, c := range cs {
		if c.Name == name {
			return c
		}
	}
	return collection{}
}

func vcal(item string, uids ...string) string {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\n")
	for _, u := range uids {
		b.WriteString("BEGIN:" + item + "\r\nUID:" + u + "\r\nDTSTAMP:20261201T100000Z\r\nSUMMARY:" + u + "\r\n")
		if item == "VEVENT" {
			b.WriteString("DTSTART:20261210T100000Z\r\nDTEND:20261210T110000Z\r\n")
		}
		b.WriteString("END:" + item + "\r\n")
	}
	b.WriteString("END:VCALENDAR\r\n")
	return b.String()
}

// importICS imports an iCalendar file into one calendar or list.
func (e *archiveEnv) importICS(c []*http.Cookie, target, body string) {
	e.t.Helper()
	rec := e.do(http.MethodPost, target, body, c, "Content-Type", "text/calendar")
	if rec.Code != http.StatusOK {
		e.t.Fatalf("POST %s: %d %s", target, rec.Code, rec.Body)
	}
}

func (e *archiveEnv) exportOf(c []*http.Cookie, target string) string {
	e.t.Helper()
	rec := e.do(http.MethodGet, target, "", c)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("GET %s: %d %s", target, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

// importArchive stores data in the files of the person of c and imports
// it in mode; it returns the import's report.
func (e *archiveEnv) importArchive(c []*http.Cookie, username string, data []byte, mode string) map[string]any {
	e.t.Helper()
	ctx := e.t.Context()
	key := uuid.NewString()
	if _, err := e.blobs.Put(ctx, key, bytes.NewReader(data)); err != nil {
		e.t.Fatal(err)
	}
	node := "arc-" + uuid.NewString()
	e.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key)
		VALUES (?, (SELECT s.id FROM spaces s JOIN users u ON u.id = s.owner_id WHERE u.username = ?), NULL, ?, 0, ?, ?)`,
		node, username, node+".zip", len(data), key)
	var started struct {
		Task int64 `json:"task"`
	}
	e.json(c, http.MethodPost, "/api/v1/account/import", fmt.Sprintf(`{"node":%q,"mode":%q}`, node, mode), http.StatusAccepted, &started)
	// No deadline of its own (slower under -race): go test's -timeout ends a
	// task that never does.
	for {
		var state string
		var result *string
		if err := e.db.QueryRowContext(ctx, `SELECT state, result FROM tasks WHERE id = ?`, started.Task).Scan(&state, &result); err != nil {
			e.t.Fatal(err)
		}
		if state != "queued" && state != "running" {
			if state != "done" || result == nil {
				e.t.Fatalf("import task %s: %v", state, result)
			}
			var rep map[string]any
			if err := json.Unmarshal([]byte(*result), &rep); err != nil {
				e.t.Fatal(err)
			}
			return rep
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// partOf is the report's part of the addon id.
func partOf(t *testing.T, rep map[string]any, id string) map[string]any {
	t.Helper()
	addons, _ := rep["addons"].([]any)
	for _, a := range addons {
		if m, _ := a.(map[string]any); m["id"] == id {
			return m
		}
	}
	t.Fatalf("no part %s in %v", id, rep)
	return nil
}

func unzip(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r)
		_ = r.Close()
		out[f.Name] = string(b)
	}
	return out
}

// The archive of 1.9.0 against the real Calendar and Reminders: alex's
// calendars and lists go out with their colours, and into sam's account,
// merged then replaced; sam's shares stay; a 51st calendar fails alone;
// an empty file is a good import.
func TestArchiveCollectionsRealAddons(t *testing.T) {
	e := newArchiveEnv(t)

	// alex: the forms of the listings, with level; a colour POST takes.
	cals := e.calendars(e.alex)
	if len(cals) != 1 || !cals[0].Legacy || cals[0].Level != "owner" {
		t.Fatalf("alex's calendars = %+v", cals)
	}
	var made struct {
		ID string `json:"id"`
	}
	e.json(e.alex, http.MethodPost, "/api/v1/addons/calendar/calendars", `{"name":"Travail","colour":"blue"}`, http.StatusCreated, &made)
	if c := named(e.calendars(e.alex), "Travail"); c.ID != made.ID || c.Colour != "blue" || c.Level != "owner" {
		t.Fatalf("Travail = %+v", c)
	}
	e.importICS(e.alex, "/api/v1/addons/calendar/calendars/"+made.ID+"/import/merge", vcal("VEVENT", "work-1@x", "work-2@x"))
	e.json(e.alex, http.MethodPost, "/api/v1/addons/calendar/calendars", `{"name":"Sport","colour":"violet"}`, http.StatusCreated, &made)
	e.importICS(e.alex, "/api/v1/addons/calendar/calendars/"+made.ID+"/import/merge", vcal("VEVENT", "run@x"))
	e.importICS(e.alex, "/api/v1/addons/calendar/calendars/"+cals[0].ID+"/import/merge", vcal("VEVENT", "home-1@x"))
	lists := e.lists(e.alex)
	if len(lists) != 1 || !lists[0].Legacy || lists[0].Level != "owner" {
		t.Fatalf("alex's lists = %+v", lists)
	}
	e.json(e.alex, http.MethodPost, "/api/v1/addons/reminders/lists", `{"name":"Courses","colour":"green"}`, http.StatusCreated, &made)
	e.importICS(e.alex, "/api/v1/addons/reminders/lists/"+made.ID+"/import/merge", vcal("VTODO", "milk@x"))

	rec := e.do(http.MethodGet, "/api/v1/account/export", "", e.alex)
	if rec.Code != http.StatusOK {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	archive := rec.Body.Bytes()
	files := unzip(t, archive)
	if !strings.Contains(files["calendar/Travail.ics"], "UID:work-2@x") || !strings.Contains(files["reminders/Courses.ics"], "UID:milk@x") {
		t.Fatalf("archive files: %v", files)
	}
	var manifest struct {
		Format    int `json:"format"`
		Calendars []struct {
			Name, Colour string
		} `json:"calendars"`
	}
	if err := json.Unmarshal([]byte(files["orrby-export.json"]), &manifest); err != nil || manifest.Format != 2 {
		t.Fatalf("manifest %v: %s", err, files["orrby-export.json"])
	}

	// sam has a "Travail" of his own, shared with alex.
	e.json(e.sam, http.MethodPost, "/api/v1/addons/calendar/calendars", `{"name":"travail","colour":"red"}`, http.StatusCreated, &made)
	samWork := made.ID
	alexID := 0
	if err := e.db.QueryRowContext(t.Context(), `SELECT id FROM users WHERE username = 'alex'`).Scan(&alexID); err != nil {
		t.Fatal(err)
	}
	e.json(e.sam, http.MethodPut, "/api/v1/addons/calendar/calendars/"+samWork+"/shares",
		fmt.Sprintf(`{"entries":[{"kind":"user","id":%d,"level":"read"}]}`, alexID), http.StatusOK, nil)
	e.importICS(e.sam, "/api/v1/addons/calendar/calendars/"+samWork+"/import/merge", vcal("VEVENT", "sam-1@x"))

	// Merge: Travail by its name (case aside), Courses made, colours kept.
	rep := e.importArchive(e.sam, "sam", archive, "merge")
	if p := partOf(t, rep, "calendar"); p["state"] != "imported" {
		t.Fatalf("merge, calendar part = %v", p)
	}
	work := e.exportOf(e.sam, "/api/v1/addons/calendar/calendars/"+samWork+"/export")
	if !strings.Contains(work, "UID:work-1@x") || !strings.Contains(work, "UID:sam-1@x") {
		t.Errorf("merged Travail = %q", work)
	}
	// A calendar sam did not have is made with the archive's colour.
	if sport := named(e.calendars(e.sam), "Sport"); sport.Colour != "violet" || sport.Level != "owner" {
		t.Errorf("sam's Sport = %+v", sport)
	} else if got := e.exportOf(e.sam, "/api/v1/addons/calendar/calendars/"+sport.ID+"/export"); !strings.Contains(got, "UID:run@x") {
		t.Errorf("Sport = %q", got)
	}
	courses := named(e.lists(e.sam), "Courses")
	if courses.ID == "" || courses.Colour != "green" || courses.Level != "owner" {
		t.Errorf("sam's Courses = %+v", courses)
	} else if got := e.exportOf(e.sam, "/api/v1/addons/reminders/lists/"+courses.ID+"/export"); !strings.Contains(got, "UID:milk@x") {
		t.Errorf("Courses = %q", got)
	}

	// Replace: Travail holds the archive's events only, and stays shared.
	rep = e.importArchive(e.sam, "sam", archive, "replace")
	if p := partOf(t, rep, "calendar"); p["state"] != "imported" {
		t.Fatalf("replace, calendar part = %v", p)
	}
	work = e.exportOf(e.sam, "/api/v1/addons/calendar/calendars/"+samWork+"/export")
	if !strings.Contains(work, "UID:work-1@x") || strings.Contains(work, "UID:sam-1@x") {
		t.Errorf("replaced Travail = %q", work)
	}
	var shares struct {
		Entries []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	e.json(e.sam, http.MethodGet, "/api/v1/addons/calendar/calendars/"+samWork+"/shares", "", http.StatusOK, &shares)
	if len(shares.Entries) != 1 || shares.Entries[0].ID != alexID {
		t.Errorf("Travail's shares after replace = %+v", shares)
	}
	if c := named(e.calendars(e.alex), "travail"); c.ID != samWork || c.Level != "read" {
		t.Errorf("alex's view of sam's Travail = %+v", c)
	}

	// An empty file is a good import: the calendar is emptied.
	e.importICS(e.sam, "/api/v1/addons/calendar/calendars/"+samWork+"/import/replace", "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nEND:VCALENDAR\r\n")
	if work = e.exportOf(e.sam, "/api/v1/addons/calendar/calendars/"+samWork+"/export"); strings.Contains(work, "BEGIN:VEVENT") {
		t.Errorf("emptied Travail = %q", work)
	}

	// The 51st calendar: 409, and in an import it fails alone.
	for i := 0; len(e.calendars(e.sam)) < 50; i++ {
		e.json(e.sam, http.MethodPost, "/api/v1/addons/calendar/calendars", fmt.Sprintf(`{"name":"c%d"}`, i), http.StatusCreated, nil)
	}
	rec = e.do(http.MethodPost, "/api/v1/addons/calendar/calendars", `{"name":"one more"}`, e.sam, "Content-Type", "application/json")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"calendar_too_many_calendars"`) {
		t.Fatalf("51st calendar: %d %s", rec.Code, rec.Body)
	}
	e.json(e.sam, http.MethodPatch, "/api/v1/addons/calendar/calendars/"+samWork, `{"name":"Elsewhere"}`, http.StatusOK, nil)
	rep = e.importArchive(e.sam, "sam", archive, "merge")
	failed, _ := partOf(t, rep, "calendar")["failed"].([]any)
	if len(failed) != 1 || !strings.Contains(fmt.Sprint(failed[0]), "Travail") {
		t.Errorf("merge past 50 calendars: failed = %v (report %v)", failed, rep)
	}
	if got := e.exportOf(e.sam, "/api/v1/addons/reminders/lists/"+courses.ID+"/export"); !strings.Contains(got, "UID:milk@x") {
		t.Errorf("the lists after a failed calendar: %q", got)
	}
}
