package addonhost

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/notes"
	"github.com/quelquun667/orrby/internal/addons/reminders"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/storage"
)

// Erasing Notes or Reminders after the search-by-owner migration drops both
// indexes (the old emptied one and the new one) and leaves the schema as it
// was before the addon was added.
func TestEraseAfterSearchByOwnerLeavesNothing(t *testing.T) {
	for _, tc := range []struct {
		a      addon.Addon
		insert []string // each with the owner's id
	}{
		{notes.New(), []string{`INSERT INTO a_notes_notes (owner_id, title, title_key, body, created_at, updated_at) VALUES (?, 'Plan', 'plan', 'voyage', 0, 0)`}},
		// A reminder sits in a list since 1.9.0: the default list first.
		{reminders.New(), []string{
			`INSERT INTO a_reminders_lists (owner_id, legacy, epoch, created_at) VALUES (?, 1, '00000000', 0)`,
			`INSERT INTO a_reminders_reminders (owner_id, list_id, title, title_key, note, created_at, updated_at)
				VALUES (?, (SELECT id FROM a_reminders_lists WHERE legacy = 1), 'Dentiste', 'dentiste', 'mardi', 0, 0)`}},
	} {
		id := tc.a.Manifest().ID
		t.Run(id, func(t *testing.T) {
			database := testDB(t)
			ctx := t.Context()
			alex, err := store.New(database).CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local"})
			if err != nil {
				t.Fatal(err)
			}
			before := schema(t, database)
			var reg *Registry
			sched := scheduler.New(scheduler.Options{OnTooManyPanics: func(owner string) { reg.TooManyPanics(owner) }})
			reg = New(Options{DB: database, Addons: []addon.Addon{tc.a}, Scheduler: sched, StartTimeout: 2 * time.Second,
				BackupDir: t.TempDir(), DrainTimeout: time.Second})
			t.Cleanup(func() {
				reg.Stop()
				_ = sched.Stop(context.Background())
			})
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
			mustApply(t, reg, Change{ID: id})
			for _, insert := range tc.insert {
				if _, err := database.ExecContext(ctx, insert, alex.ID); err != nil {
					t.Fatal(err)
				}
			}
			if n := count(t, database, `SELECT count(*) FROM sqlite_master WHERE name IN ('a_notes_search', 'a_reminders_search')`); n != 1 {
				t.Fatalf("%d new search tables after the add", n)
			}
			// Removed keeping the data, then erased.
			mustApply(t, reg, Change{ID: id, Remove: true})
			mustApply(t, reg, Change{ID: id, Remove: true, Erase: true})
			if after := schema(t, database); !slices.Equal(after, before) {
				t.Errorf("schema after the erase differs:\nbefore %v\nafter  %v", before, after)
			}
			if n := count(t, database, `SELECT count(*) FROM sqlite_master WHERE substr(name, 1, ?) = ?`,
				len(addon.TablePrefix(id)), addon.TablePrefix(id)); n != 0 {
				t.Errorf("%d objects of %s left", n, id)
			}
		})
	}
}
