package addonhost

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/calendar"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/storage"
)

// Removing Calendar keeps its events, which are back when it is added
// again; removing it with erase drops its tables, the changed occurrences
// and the search index included, and leaves the schema as it was before.
func TestCalendarRemoveKeepsThenEraseLeavesNothing(t *testing.T) {
	database := testDB(t)
	ctx := t.Context()
	alex, err := store.New(database).CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	before := schema(t, database)
	var reg *Registry
	sched := scheduler.New(scheduler.Options{OnTooManyPanics: func(owner string) { reg.TooManyPanics(owner) }})
	reg = New(Options{DB: database, Addons: []addon.Addon{calendar.New()}, Scheduler: sched, StartTimeout: 2 * time.Second,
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
	mustApply(t, reg, Change{ID: calendar.ID})
	// An event sits in a calendar since 1.9.0: the default one first.
	if _, err := database.ExecContext(ctx, `INSERT INTO a_calendar_calendars (owner_id, legacy, epoch, created_at)
		VALUES (?, 1, '00000000', 0)`, alex.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO a_calendar_events (id, owner_id, calendar_id, title, title_key,
		start_local, end_local, tz, start_at, end_at, repeat, created_at, updated_at)
		VALUES (7, ?, (SELECT id FROM a_calendar_calendars WHERE owner_id = ? AND legacy = 1), 'Dentiste', 'dentiste',
		'2026-11-24T14:30', '2026-11-24T15:00', 'UTC', 0, 0, 'weekly', 0, 0)`, alex.ID, alex.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO a_calendar_exceptions (event_id, owner_id, calendar_id, occurrence,
		cancelled, updated_at) VALUES (7, ?, (SELECT calendar_id FROM a_calendar_events WHERE id = 7), '2026-12-01T14:30', 1, 0)`, alex.ID); err != nil {
		t.Fatal(err)
	}
	mustApply(t, reg, Change{ID: calendar.ID, Remove: true})
	if n := count(t, database, `SELECT count(*) FROM a_calendar_events`); n != 1 {
		t.Fatalf("%d events kept after a remove", n)
	}
	mustApply(t, reg, Change{ID: calendar.ID})
	if n := count(t, database, `SELECT count(*) FROM a_calendar_exceptions`); n != 1 {
		t.Fatalf("%d exceptions after adding it again", n)
	}
	mustApply(t, reg, Change{ID: calendar.ID, Remove: true})
	mustApply(t, reg, Change{ID: calendar.ID, Remove: true, Erase: true})
	if after := schema(t, database); !slices.Equal(after, before) {
		t.Errorf("schema after the erase differs:\nbefore %v\nafter  %v", before, after)
	}
	if n := count(t, database, `SELECT count(*) FROM sqlite_master WHERE substr(name, 1, ?) = ?`,
		len(addon.TablePrefix(calendar.ID)), addon.TablePrefix(calendar.ID)); n != 0 {
		t.Errorf("%d objects of the calendar left", n)
	}
}
