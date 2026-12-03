package addonhost

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
	"github.com/quelquun667/orrby/internal/secrets"
)

// A Start that ignores its context and overruns its time puts the addon in
// error at once (routes answer 503, the Host refuses work), but Stop is
// called only once Start returned: the two never overlap.
func TestStopNeverOverlapsAStartThatOverranItsTime(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "slow")
	var inStart, overlap atomic.Bool
	slow := &fake{
		id: "slow",
		start: func(context.Context, addon.Host) error {
			inStart.Store(true)
			time.Sleep(600 * time.Millisecond)
			inStart.Store(false)
			return nil
		},
		onStop: func() {
			if inStart.Load() {
				overlap.Store(true)
			}
		},
	}
	reg, _ := newRegistry(t, database, slow)
	began := time.Now()
	if err := reg.Boot(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 450*time.Millisecond {
		t.Fatalf("Boot waited for the Start that overran: %s", took)
	}
	if _, state := reg.Route("slow"); state != api.AddonInError {
		t.Fatalf("state %v", state)
	}
	if got := lastError(t, database, "slow"); !strings.HasPrefix(got.String, "start: did not return") {
		t.Fatalf("last_error %q", got.String)
	}
	if slow.stopped.Load() != 0 {
		t.Fatal("Stop called while Start still runs")
	}
	if _, err := (*slow.host.Load()).LastChange(t.Context()); err == nil {
		t.Fatal("the Host of an addon in error still works")
	}
	schedtest.Eventually(t, "Stop once Start returned", func() bool { return slow.stopped.Load() == 1 })
	if overlap.Load() {
		t.Fatal("Stop ran while Start was running")
	}
}

// Requires is checked at boot: a dependency that is absent, in error or
// listed after the addon leaves the addon in error with the reason.
func TestBootChecksRequires(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "needsabsent", "needsbroken", "needslater", "broken", "later", "fine", "needsfine")
	broken := &fake{id: "broken", start: func(context.Context, addon.Host) error { return errBoom }}
	needsAbsent := &fake{id: "needsabsent", requires: []string{"ghost"}}
	needsBroken := &fake{id: "needsbroken", requires: []string{"broken"}}
	fine := &fake{id: "fine"}
	needsFine := &fake{id: "needsfine", requires: []string{"fine"}}
	needsLater := &fake{id: "needslater", requires: []string{"later"}}
	later := &fake{id: "later"}
	reg, _ := newRegistry(t, database, broken, needsAbsent, needsBroken, fine, needsFine, needsLater, later)
	if err := reg.Boot(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	for id, dep := range map[string]string{"needsabsent": "ghost", "needsbroken": "broken", "needslater": "later"} {
		if _, state := reg.Route(id); state != api.AddonInError {
			t.Errorf("%s: state %v", id, state)
		}
		if got := lastError(t, database, id); got.String != "requires: "+dep+" is not running" {
			t.Errorf("%s: last_error %q", id, got.String)
		}
	}
	if _, state := reg.Route("needsfine"); state != api.AddonRunning || needsFine.started.Load() != 1 {
		t.Errorf("needsfine: state %v, started %d", state, needsFine.started.Load())
	}
	if needsAbsent.started.Load()+needsBroken.started.Load()+needsLater.started.Load() != 0 {
		t.Error("an addon started although its dependency does not run")
	}
}

// An addon put in error takes the addons that require it with it, the last
// started first, and says why.
func TestTooManyPanicsFailsTheDependents(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "base", "user", "deep", "other")
	var mu sync.Mutex
	var stops []string
	record := func(id string) func() {
		return func() { mu.Lock(); stops = append(stops, id); mu.Unlock() }
	}
	base := &fake{id: "base", onStop: record("base"), start: func(_ context.Context, h addon.Host) error {
		h.Go("explodes", func(context.Context) { panic("task boom") })
		return nil
	}}
	user := &fake{id: "user", requires: []string{"base"}, onStop: record("user")}
	deep := &fake{id: "deep", requires: []string{"user"}, onStop: record("deep")}
	other := &fake{id: "other"}
	reg, _ := newRegistry(t, database, base, user, deep, other)
	if err := reg.Boot(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	schedtest.Eventually(t, "the whole chain stopped", func() bool {
		return lastError(t, database, "base").Valid
	})
	for _, id := range []string{"base", "user", "deep"} {
		if _, state := reg.Route(id); state != api.AddonInError {
			t.Errorf("%s: state %v", id, state)
		}
	}
	if _, state := reg.Route("other"); state != api.AddonRunning {
		t.Errorf("an unrelated addon: state %v", state)
	}
	if got := lastError(t, database, "user"); got.String != "requires: base is in error" {
		t.Errorf("user: last_error %q", got.String)
	}
	if got := lastError(t, database, "deep"); got.String != "requires: user is in error" {
		t.Errorf("deep: last_error %q", got.String)
	}
	if got := lastError(t, database, "base"); got.String != "tasks: too many panics" {
		t.Errorf("base: last_error %q", got.String)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(stops, ",") != "deep,user,base" {
		t.Errorf("stop order %v, want deep, user, base", stops)
	}
}

// last_error is cut on a character boundary.
func TestLastErrorStaysValidUTF8WhenCut(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "xx")
	reg, _ := newRegistry(t, database)
	for _, pad := range []string{"", "a"} {
		reg.recordError("xx", pad+strings.Repeat("é", 800))
		got := lastError(t, database, "xx").String
		if !utf8.ValidString(got) || len(got) > lastErrorMax || len(got) < lastErrorMax-3 {
			t.Errorf("pad %q: valid %v, length %d", pad, utf8.ValidString(got), len(got))
		}
	}
}

// panicsManifest is an addon whose Manifest panics.
type panicsManifest struct{ *fake }

func (panicsManifest) Manifest() addon.Manifest { panic("manifest boom") }

// An addon whose Manifest panics is left out (its id is unknown) and does
// not stop the others; Boot says that an added addon missing from the build
// may be it.
func TestAManifestThatPanicsIsLoggedAtBoot(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "good", "mystery")
	var logs bytes.Buffer
	sched := scheduler.New(scheduler.Options{})
	good := &fake{id: "good"}
	reg := New(Options{
		DB: database, Scheduler: sched, Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		Addons: []addon.Addon{panicsManifest{&fake{id: "mystery"}}, good},
	})
	t.Cleanup(func() { reg.Stop(); _ = sched.Stop(context.Background()) })
	if err := reg.Boot(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if _, state := reg.Route("good"); state != api.AddonRunning {
		t.Fatalf("good: %v", state)
	}
	if out := logs.String(); !strings.Contains(out, "manifest panics") || !strings.Contains(out, "addon=mystery") {
		t.Fatalf("Boot did not say that mystery may be the addon whose manifest panics:\n%s", out)
	}
}

// The Host's secrets are the vault's addon.<id>.<field>, and the Host's
// Caller answers only while the addon runs.
func TestHostSecretsAndCaller(t *testing.T) {
	database := testDB(t)
	vault, err := secrets.Open(t.Context(), database, slog.New(slog.DiscardHandler), filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	markAdded(t, database, "probe")
	probe := &fake{id: "probe"}
	reg, _ := newRegistryWith(t, database, vault, probe)
	if err := reg.Boot(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	h := *probe.host.Load()
	ctx := t.Context()

	if err := h.Secrets().Put(ctx, "token", addon.NewSecret("s3cret")); err != nil {
		t.Fatal(err)
	}
	got, err := h.Secrets().Get(ctx, "token")
	if err != nil || got.Reveal() != "s3cret" {
		t.Fatalf("Get: %v %v", got, err)
	}
	direct, err := vault.Get(ctx, "addon.probe.token")
	if err != nil || direct.Reveal() != "s3cret" {
		t.Fatalf("the vault under addon.probe.token: %v %v", direct, err)
	}

	asUser := api.ContextWithUser(ctx, store.User{ID: 7, Username: "alex"})
	if a, ok := h.Caller(asUser); !ok || a.ID != 7 || a.Username != "alex" {
		t.Fatalf("Caller while running: %+v %v", a, ok)
	}
	if _, ok := h.Caller(ctx); ok {
		t.Fatal("Caller without a signed-in user")
	}
	reg.Stop()
	if _, ok := h.Caller(asUser); ok {
		t.Fatal("Caller answers after the addon stopped")
	}
	if _, err := h.Secrets().Get(ctx, "token"); err == nil {
		t.Fatal("Secrets answer after the addon stopped")
	}
}

var errBoom = errors.New("boom")
