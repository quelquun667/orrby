package addonhost

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/notes"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/storage"
)

// Deleting a note takes its links in the same transaction, through the real
// core: Links.UnlinkObjectIn in a transaction that is rolled back leaves the
// links as they were, and the delete of a note leaves none behind.
func TestNoteDeleteTakesItsLinksInOneTransaction(t *testing.T) {
	database := testDB(t)
	ctx := t.Context()
	q := store.New(database)
	alex, err := q.CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO spaces (id, name, type) VALUES (300, 'Team', 'managed')`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('doc', 300, NULL, 'plan.txt', 0)`,
		`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
			VALUES (300, NULL, 'user', ` + strconv.FormatInt(alex.ID, 10) + `, 'read')`,
	} {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	var reg *Registry
	sched := scheduler.New(scheduler.Options{OnTooManyPanics: func(owner string) { reg.TooManyPanics(owner) }})
	reg = New(Options{DB: database, Addons: []addon.Addon{notes.New()}, Scheduler: sched, StartTimeout: 2 * time.Second,
		BackupDir: t.TempDir(), DrainTimeout: time.Second})
	t.Cleanup(func() { reg.Stop(); _ = sched.Stop(context.Background()) })
	blobs, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{Logger: slog.New(slog.DiscardHandler), DB: database, Storage: blobs,
		UploadDir: t.TempDir(), Addons: reg})
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Boot(ctx, srv); err != nil {
		t.Fatal(err)
	}
	mustApply(t, reg, Change{ID: notes.ID})
	call := func(method, target, body string, want int, out any) {
		t.Helper()
		h, _ := reg.Route(notes.ID)
		req := httptest.NewRequestWithContext(api.ContextWithUser(ctx, alex), method, target, strings.NewReader(body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s, want %d", method, target, rec.Code, rec.Body, want)
		}
		if out != nil {
			_ = json.Unmarshal(rec.Body.Bytes(), out)
		}
	}
	links := func() int {
		var n int
		if err := database.QueryRowContext(ctx, `SELECT count(*) FROM node_links WHERE addon_id = 'notes'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	var note struct{ ID string }
	call(http.MethodPost, "/notes", `{"title":"Note d'Alex"}`, http.StatusCreated, &note)
	call(http.MethodPut, "/notes/"+note.ID+"/links/doc", "", http.StatusNoContent, nil)
	if links() != 1 {
		t.Fatalf("links before = %d, want 1", links())
	}
	// The link is Alex's: the core records who made it, which is what lets it
	// delete the links of an account with the account.
	var by int64
	if err := database.QueryRowContext(ctx, `SELECT created_by FROM node_links WHERE addon_id = 'notes'`).Scan(&by); err != nil || by != alex.ID {
		t.Fatalf("link made by %d (%v), want the note's author %d", by, err, alex.ID)
	}

	// A rolled-back transaction leaves the link.
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.UnlinkObjectIn(ctx, tx, notes.ID, note.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if links() != 1 {
		t.Errorf("links after a rolled-back unlink = %d, want 1", links())
	}
	// The delete of the note takes it.
	call(http.MethodDelete, "/notes/"+note.ID, "", http.StatusNoContent, nil)
	if links() != 0 {
		t.Errorf("links after the note was deleted = %d, want 0", links())
	}
}
