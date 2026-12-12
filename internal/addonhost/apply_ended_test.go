package addonhost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/calendar"
	"github.com/quelquun667/orrby/internal/addons/notes"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/storage"
)

// #329 (limit B of #352): an erase asked by an administrator demoted while
// the request runs erases nothing, whether the role goes before the plan
// begins or while the database is copied first. The plan runs on a context
// detached from the request: the decision to begin is taken on the
// request's. A removal of a demoted administrator removes nothing either.
func TestApplyOfADemotedAdministratorErasesNothing(t *testing.T) {
	for _, c := range []struct {
		name  string
		when  string // before, copy (during the copy), stop (once the addon is stopped)
		erase bool
	}{
		{"erase, demoted before", "before", true},
		{"erase, demoted during the copy", "copy", true},
		// #329, security review of #363: the role withdrawn after the last
		// question of the plan, while the addon stops; the erase asks again.
		{"erase, demoted once the addon is stopped", "stop", true},
		// The role withdrawn while the data kept outside the tables is
		// erased, just before the erase transaction begins: only the
		// question right after BeginTx (the write lock held) sees it.
		{"erase, demoted before the erase transaction", "begin", true},
		// A removal takes no copy: only the first question stops it.
		{"removal, demoted before", "before", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			database := testDB(t)
			ctx := t.Context()
			admin, err := store.New(database).CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local", IsAdmin: true})
			if err != nil {
				t.Fatal(err)
			}
			var reg *Registry
			sched := scheduler.New(scheduler.Options{OnTooManyPanics: func(owner string) { reg.TooManyPanics(owner) }})
			backups := t.TempDir()
			reg = New(Options{DB: database, Addons: []addon.Addon{calendar.New()}, Scheduler: sched, StartTimeout: 2 * time.Second,
				BackupDir: backups, DrainTimeout: time.Second})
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
				VALUES (?, 1, '00000000', 0)`, admin.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := database.ExecContext(ctx, `INSERT INTO a_calendar_events (id, owner_id, calendar_id, title, title_key,
				start_local, end_local, tz, start_at, end_at, repeat, created_at, updated_at)
				VALUES (7, ?, (SELECT id FROM a_calendar_calendars WHERE owner_id = ? AND legacy = 1), 'Dentiste', 'dentiste',
				'2026-11-24T14:30', '2026-11-24T15:00', 'UTC', 0, 0, 'none', 0, 0)`, admin.ID, admin.ID); err != nil {
				t.Fatal(err)
			}
			// #329, integration review of #363: the copies earlier plans
			// left (the add above pruned to keepBackups); a plan refused
			// after its copy removes none of them.
			old, _ := filepath.Glob(filepath.Join(backups, "orrby-before-*.db"))
			for i := len(old); i < keepBackups; i++ {
				p := filepath.Join(backups, fmt.Sprintf("orrby-before-%s-2020010%dT000000Z.db", backupWhat, i+1))
				if err := os.WriteFile(p, []byte("an old copy"), 0o600); err != nil {
					t.Fatal(err)
				}
				old = append(old, p)
			}

			// The request of an administrator, let in by the role
			// (requireAdmin), then the role withdrawn.
			g := inflight.New()
			req, leave := g.Enter(context.Background(), g.Ticket(), admin.ID, []byte("a session"))
			defer leave()
			if !inflight.UseAdmin(req) {
				t.Fatal("the request was not let in as an administrator")
			}
			demote := func() {
				if err := g.RunTx(context.Background(), database, func(tx *sql.Tx) error {
					return g.AccountChanged(context.Background(), tx, inflight.Scope{UserID: admin.ID, AdminOnly: true})
				}); err != nil {
					t.Fatal(err)
				}
			}
			switch c.when {
			case "copy":
				testHookAfterCopy = demote
				t.Cleanup(func() { testHookAfterCopy = nil })
			case "begin":
				testHookBeforeBegin = func() { testHookBeforeBegin = nil; demote() }
				t.Cleanup(func() { testHookBeforeBegin = nil })
			case "stop":
				testHookBeforeErase = func() { testHookBeforeErase = nil; demote() }
				t.Cleanup(func() { testHookBeforeErase = nil })
			default:
				demote()
			}
			_, err = reg.Apply(req, Plan{Changes: []Change{{ID: calendar.ID, Remove: true, Erase: c.erase}}})
			if !errors.Is(err, inflight.ErrAdminWithdrawn) {
				t.Errorf("Apply: err = %v, want ErrAdminWithdrawn", err)
			}
			if n := count(t, database, `SELECT count(*) FROM a_calendar_events`); n != 1 {
				t.Errorf("%d events left, want 1: the erase ran", n)
			}
			// Stopped once the role goes after the stop: it was not erased.
			if st := stateOf(reg.byID[calendar.ID]); c.when != "stop" && c.when != "begin" && st != api.AddonRunning {
				t.Errorf("calendar is in state %d, want still running", st)
			}
			for _, p := range old {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("an older copy went for a plan that changed nothing: %v", err)
				}
			}
		})
	}
}

// #329, security review of #363: every step of a plan asks again whether its
// request ended. A plan of two removals whose administrator is demoted
// between the steps does the first and leaves the second addon running.
func TestApplyAsksBeforeEachStepOfAPlan(t *testing.T) {
	database := testDB(t)
	ctx := t.Context()
	admin, err := store.New(database).CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	var reg *Registry
	sched := scheduler.New(scheduler.Options{OnTooManyPanics: func(owner string) { reg.TooManyPanics(owner) }})
	reg = New(Options{DB: database, Addons: []addon.Addon{calendar.New(), notes.New()}, Scheduler: sched, StartTimeout: 2 * time.Second,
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
	mustApply(t, reg, Change{ID: calendar.ID}, Change{ID: notes.ID})

	g := inflight.New()
	req, leave := g.Enter(context.Background(), g.Ticket(), admin.ID, []byte("a session"))
	defer leave()
	if !inflight.UseAdmin(req) {
		t.Fatal("the request was not let in as an administrator")
	}
	var seen []string
	testHookBeforeStep = func(id string) {
		seen = append(seen, id)
		if len(seen) != 2 {
			return
		}
		if err := g.RunTx(context.Background(), database, func(tx *sql.Tx) error {
			return g.AccountChanged(context.Background(), tx, inflight.Scope{UserID: admin.ID, AdminOnly: true})
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { testHookBeforeStep = nil })
	_, err = reg.Apply(req, Plan{Changes: []Change{{ID: calendar.ID, Remove: true}, {ID: notes.ID, Remove: true}}})
	if !errors.Is(err, inflight.ErrAdminWithdrawn) {
		t.Errorf("Apply: err = %v, want ErrAdminWithdrawn", err)
	}
	if len(seen) != 2 {
		t.Fatalf("the hook ran for %v, want 2 steps", seen)
	}
	running := 0
	for _, id := range seen {
		if stateOf(reg.byID[id]) == api.AddonRunning {
			running++
		}
	}
	if running != 1 {
		t.Errorf("%d of the two addons still running, want 1: the second step ran after the demotion", running)
	}
}
