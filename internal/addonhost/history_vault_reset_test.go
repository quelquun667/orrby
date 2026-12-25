package addonhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/history"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/secrets"
)

// restartWithData is historyEnv.restart with a data directory (a reset of
// the secrets store copies the database there first); it returns the
// server, whose ResetSecrets the command line calls.
func (e *historyEnv) restartWithData(t *testing.T, vault *secrets.Store) *api.Server {
	t.Helper()
	e.reg.Stop()
	sched := scheduler.New(scheduler.Options{})
	reg := New(Options{DB: e.db, Logger: slog.New(slog.DiscardHandler), Addons: []addon.Addon{history.New()},
		Scheduler: sched, Secrets: vault, StartTimeout: 2 * time.Second, BackupDir: e.backups, DrainTimeout: time.Second})
	t.Cleanup(func() { reg.Stop(); _ = sched.Stop(context.Background()) })
	srv, err := api.NewServer(api.Options{Logger: slog.New(slog.DiscardHandler), DB: e.db, MountsDir: t.TempDir(),
		PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, Storage: e.st, UploadDir: t.TempDir(), Addons: reg,
		Secrets: vault, DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Boot(t.Context(), srv); err != nil {
		t.Fatal(err)
	}
	e.reg = reg
	e.h = srv.Handler(fstest.MapFS{"200.html": {Data: []byte("<!doctype html>")}})
	return srv
}

// putText stores body under a new key.
func (e *historyEnv) putText(body string) string {
	e.t.Helper()
	k := uuid.NewString()
	if _, err := e.st.Put(e.t.Context(), k, strings.NewReader(body)); err != nil {
		e.t.Fatal(err)
	}
	return k
}

// versionSums lists the ids of the file's versions and the sorted SHA-256
// of their contents, read through the history's routes; it fails the test
// unless every route answers 200.
func (e *historyEnv) versionSums(t *testing.T, file string) (ids, sums []string) {
	t.Helper()
	code, b := e.historyOf(http.MethodGet, "/nodes/"+file+"/versions", "", e.user)
	vs, ok := b["versions"].([]any)
	if code != http.StatusOK || !ok {
		t.Fatalf("versions: %d %v, want 200", code, b)
	}
	for _, v := range vs {
		id, _ := v.(map[string]any)["id"].(string)
		rec := e.do(http.MethodGet, "/api/v1/addons/history/nodes/"+file+"/versions/"+id+"/content", "", e.user)
		if rec.Code != http.StatusOK {
			t.Fatalf("content of version %s: %d %s", id, rec.Code, rec.Body.String())
		}
		s := sha256.Sum256(rec.Body.Bytes())
		ids = append(ids, id)
		sums = append(sums, hex.EncodeToString(s[:]))
	}
	slices.Sort(sums)
	return ids, sums
}

// lockedVault opens a store on e's database whose sealed secret it cannot
// open: secret.key lost.
func (e *historyEnv) lockedVault(t *testing.T) *secrets.Store {
	t.Helper()
	first, err := secrets.Open(t.Context(), e.db, nil, filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Put(t.Context(), "test.locked", secrets.NewValue("x")); err != nil && !errors.Is(err, secrets.ErrLocked) {
		t.Fatal(err)
	}
	vault, err := secrets.Open(t.Context(), e.db, nil, filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	if !vault.Locked() {
		t.Fatal("the store is not locked")
	}
	return vault
}

// After `orrby secrets reset` in a running Orrby whose store was locked at
// boot, the version history works again without a restart, with every
// version of before and its content; the version ids change (they derive
// from secret.key). The same through Administration > Storage, the key lost
// a second time (#142).
func TestVaultResetBringsHistoryBackWithoutRestart(t *testing.T) {
	e := newHistoryEnv(t)
	e.exec(`INSERT INTO spaces (id, name, type) VALUES (300, 'Team', 'managed')`)
	const f1 = "11111111-1111-4111-8111-111111111111"
	e.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES (?, 300, NULL, 'plan.txt', 0, 11, ?)`,
		f1, e.putText("first draft"))
	e.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (300, NULL, 'user', (SELECT id FROM users WHERE username = 'sam'), 'read')`)
	mustApply(t, e.reg, Change{ID: history.ID})
	time.Sleep(1100 * time.Millisecond)
	e.exec(`UPDATE nodes SET object_key = ?, size = 12 WHERE id = ?`, e.putText("second draft"), f1)
	time.Sleep(1100 * time.Millisecond)
	e.exec(`UPDATE nodes SET object_key = ?, size = 11 WHERE id = ?`, e.putText("third draft"), f1)
	idsBefore, sumsBefore := e.versionSums(t, f1)
	if len(sumsBefore) < 2 {
		t.Fatalf("%d versions before the reset, want at least 2", len(sumsBefore))
	}

	srv := e.restartWithData(t, e.lockedVault(t))
	if st := stateOf(e.reg.byID[history.ID]); st != api.AddonInError {
		t.Fatalf("state %v with the store locked, want in error", st)
	}
	if code, b := e.historyOf(http.MethodGet, "/nodes/"+f1+"/versions", "", e.user); code != http.StatusServiceUnavailable || codeOf(b) != "addon_in_error" {
		t.Fatalf("versions with the store locked: %d %v, want 503 addon_in_error", code, b)
	}

	if _, err := srv.ResetSecrets(t.Context(), "test"); err != nil {
		t.Fatal(err)
	}
	if st := stateOf(e.reg.byID[history.ID]); st != api.AddonRunning {
		t.Fatalf("state %v right after the reset, want running (no restart)", st)
	}
	idsReset, sumsReset := e.versionSums(t, f1)
	if !slices.Equal(sumsReset, sumsBefore) {
		t.Errorf("version contents after the reset %v, want %v", sumsReset, sumsBefore)
	}
	for _, id := range idsBefore {
		if slices.Contains(idsReset, id) {
			t.Errorf("version id %s kept across the reset of secret.key", id)
		}
	}

	// A link made before the reset no longer opens; the version stays.
	if rec := e.do(http.MethodGet, "/api/v1/addons/history/nodes/"+f1+"/versions/"+idsBefore[0]+"/content", "", e.user); rec.Code == http.StatusOK {
		t.Errorf("a version id of before the reset still opens")
	}

	// secret.key lost again, the reset made from the Storage page this time.
	srv = e.restartWithData(t, e.lockedVault(t))
	if st := stateOf(e.reg.byID[history.ID]); st != api.AddonInError {
		t.Fatalf("state %v with the store locked again, want in error", st)
	}
	rec := e.do(http.MethodGet, "/api/v1/admin/storage", "", e.admin)
	var page struct {
		Vault struct {
			Fingerprint string `json:"fingerprint"`
		} `json:"vault"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil || page.Vault.Fingerprint == "" {
		t.Fatalf("storage page: %d %s", rec.Code, rec.Body.String())
	}
	e.want(e.do(http.MethodPost, "/api/v1/admin/storage/vault/reset",
		`{"confirm":true,"fingerprint":"`+page.Vault.Fingerprint+`"}`, e.admin), http.StatusOK)
	if st := stateOf(e.reg.byID[history.ID]); st != api.AddonRunning {
		t.Fatalf("state %v right after the reset from the Storage page, want running", st)
	}
	idsPage, sumsPage := e.versionSums(t, f1)
	if !slices.Equal(sumsPage, sumsBefore) {
		t.Errorf("version contents after the second reset %v, want %v", sumsPage, sumsBefore)
	}
	for _, id := range idsReset {
		if slices.Contains(idsPage, id) {
			t.Errorf("version id %s kept across the second reset of secret.key", id)
		}
	}
	_ = srv
}

// errVaultLocked is what the history's Enable answers while the secrets
// store is locked (historyReader's error).
var errVaultLocked = fmt.Errorf("addon host: version history: derive the key of the version ids: %w", secrets.ErrKeyUnavailable)

// bootHistoryFake boots a registry whose history addon is a fake with
// start, and returns its entry.
func bootHistoryFake(t *testing.T, start func(context.Context, addon.Host) error) (*Registry, *fake, *entry) {
	t.Helper()
	database := testDB(t)
	markAdded(t, database, historyAddonID)
	f := &fake{id: historyAddonID, start: start}
	reg, _ := newRegistry(t, database, f)
	if err := reg.Boot(t.Context(), fakeCore{}); err != nil {
		t.Fatal(err)
	}
	return reg, f, reg.byID[historyAddonID]
}

// A reset of the secrets store starts again the history put in error
// because the store was locked, and that history only (#142).
func TestVaultResetStartsOnlyAHistoryInErrorForTheLockedStore(t *testing.T) {
	var locked atomic.Bool
	locked.Store(true)
	reg, f, e := bootHistoryFake(t, func(context.Context, addon.Host) error {
		if locked.Load() {
			return errVaultLocked
		}
		return nil
	})
	if run := e.cur.Load(); run == nil || run.state != api.AddonInError || !run.vaultLocked || f.started.Load() != 1 {
		t.Fatalf("at boot with the store locked: %+v, started %d; want in error for the locked store", run, f.started.Load())
	}
	locked.Store(false)
	reg.VaultReset(t.Context())
	if st := stateOf(e); st != api.AddonRunning || f.started.Load() != 2 {
		t.Fatalf("after the reset: %v, started %d; want running, started again once", st, f.started.Load())
	}
	// Running now: a second reset starts nothing.
	reg.VaultReset(t.Context())
	if st := stateOf(e); st != api.AddonRunning || f.started.Load() != 2 {
		t.Fatalf("after a second reset: %v, started %d; want running, not started again", st, f.started.Load())
	}
}

// A reset of the secrets store leaves alone a history that is not in error
// for the locked store: a running one, one in error for another reason
// (its Start failed otherwise, its tasks panicked), one whose migration
// failed (it would migrate again without a copy of the database before),
// and one whose start that overran its time has not returned yet (#142).
func TestVaultResetLeavesOtherHistoriesAlone(t *testing.T) {
	t.Run("running", func(t *testing.T) {
		reg, f, e := bootHistoryFake(t, nil)
		reg.VaultReset(t.Context())
		if st := stateOf(e); st != api.AddonRunning || f.started.Load() != 1 || f.stopped.Load() != 0 {
			t.Fatalf("%v, started %d, stopped %d; want running, started once", st, f.started.Load(), f.stopped.Load())
		}
	})
	t.Run("start failed otherwise", func(t *testing.T) {
		reg, f, e := bootHistoryFake(t, func(context.Context, addon.Host) error {
			return errors.New("open the index: no space left on device")
		})
		reg.VaultReset(t.Context())
		if st := stateOf(e); st != api.AddonInError || f.started.Load() != 1 {
			t.Fatalf("%v, started %d; want in error, not started again", st, f.started.Load())
		}
	})
	t.Run("too many panics", func(t *testing.T) {
		reg, f, e := bootHistoryFake(t, nil)
		reg.TooManyPanics(ownerPrefix + historyAddonID)
		if st := stateOf(e); st != api.AddonInError {
			t.Fatalf("after too many panics: %v, want in error", st)
		}
		reg.VaultReset(t.Context())
		if st := stateOf(e); st != api.AddonInError || f.started.Load() != 1 {
			t.Fatalf("%v, started %d; want in error, not started again", st, f.started.Load())
		}
	})
	t.Run("migration failed", func(t *testing.T) {
		reg, f, e := bootHistoryFake(t, func(context.Context, addon.Host) error { return errors.New("not started") })
		// A migration that failed while the store was locked: the error
		// matches secrets.ErrLocked, the migration failed all the same.
		run := failedRun("migrations", fmt.Errorf("migrate: %w", errVaultLocked))
		if !run.migrationFailed || !run.vaultLocked {
			t.Fatalf("failedRun: %+v, want a failed migration that names the locked store", run)
		}
		e.cur.Store(run)
		reg.VaultReset(t.Context())
		if cur := e.cur.Load(); cur != run || f.started.Load() != 1 {
			t.Fatalf("%+v, started %d; want the failed migration kept, nothing migrated or started again", cur, f.started.Load())
		}
	})
	t.Run("start not returned yet", func(t *testing.T) {
		reg, f, e := bootHistoryFake(t, func(context.Context, addon.Host) error { return errVaultLocked })
		settling := make(chan struct{})
		reg.mu.Lock()
		e.settling = settling
		reg.mu.Unlock()
		reg.VaultReset(t.Context())
		if st := stateOf(e); st != api.AddonInError || f.started.Load() != 1 {
			t.Fatalf("%v, started %d; want in error, not started again before the last start returned", st, f.started.Load())
		}
		close(settling)
		reg.VaultReset(t.Context())
		if f.started.Load() != 2 {
			t.Fatalf("started %d once the last start returned, want 2", f.started.Load())
		}
	})
}
