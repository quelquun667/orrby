package addonhost

import (
	"slices"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
)

// anyFake is a fake with a RequiresAny and capabilities.
type anyFake struct {
	*fake
	any  []string
	caps []string
}

func (f anyFake) Manifest() addon.Manifest {
	m := f.fake.Manifest()
	m.RequiresAny, m.Capabilities = f.any, f.caps
	return m
}

// source is a fake addon that serves a collection.
type source struct {
	*fake
	*addontest.SyncSource
}

// At boot an addon whose RequiresAny has none running is in error
// "requires"; one of the list running is enough.
func TestBootChecksRequiresAny(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "one", "top", "orphan")
	top := anyFake{fake: &fake{id: "top"}, any: []string{"one", "two"}}
	orphan := anyFake{fake: &fake{id: "orphan"}, any: []string{"two", "ghost"}}
	reg, _ := newRegistry(t, database, &fake{id: "one"}, &fake{id: "two"}, top, orphan)
	if err := reg.Boot(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if _, state := reg.Route("top"); state != api.AddonRunning {
		t.Errorf("top with one running: %v", state)
	}
	if _, state := reg.Route("orphan"); state != api.AddonInError {
		t.Errorf("orphan with none running: %v", state)
	}
	if got := lastError(t, database, "orphan"); got.String != "requires: none of two, ghost is running" {
		t.Errorf("orphan's error: %q", got.String)
	}
}

// A plan that adds an addon and one of its RequiresAny starts that one
// first.
func TestApplyStartsTheRequiresAnyFirst(t *testing.T) {
	database := testDB(t)
	top := anyFake{fake: &fake{id: "top"}, any: []string{"one", "two"}}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, &fake{id: "one"}, &fake{id: "two"}, top)
	out := mustApply(t, reg, Change{ID: "top"}, Change{ID: "two"})
	var got []string
	for _, r := range out.Results {
		got = append(got, r.ID)
		if r.State != api.AddonRunning {
			t.Errorf("%s is %v", r.ID, r.State)
		}
	}
	if !slices.Equal(got, []string{"two", "top"}) {
		t.Fatalf("ran in the order %v, want two, top", got)
	}
}

// Removing one of a RequiresAny while another runs warns of nothing and
// changes nothing; removing the last one warns, then puts the addon in
// error.
func TestRemovingTheLastOfRequiresAny(t *testing.T) {
	database := testDB(t)
	top := anyFake{fake: &fake{id: "top"}, any: []string{"one", "two"}}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, &fake{id: "one"}, &fake{id: "two"}, top)
	mustApply(t, reg, Change{ID: "one"}, Change{ID: "two"}, Change{ID: "top"})
	warned := func(id string) bool {
		t.Helper()
		imp, err := reg.Impact(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Contains(imp.Warnings, warnRequired)
	}
	if warned("one") || warned("two") {
		t.Error("a warning while the other one runs")
	}
	mustApply(t, reg, Change{ID: "two", Remove: true})
	if _, state := reg.Route("top"); state != api.AddonRunning {
		t.Fatalf("top once two is removed: %v", state)
	}
	if !warned("one") {
		t.Error("no warning for the last one that runs")
	}
	mustApply(t, reg, Change{ID: "one", Remove: true})
	if _, state := reg.Route("top"); state != api.AddonInError {
		t.Fatalf("top once both are removed: %v", state)
	}
	if got := lastError(t, database, "top"); got.String != "requires: one was removed" {
		t.Errorf("top's error: %q", got.String)
	}
}

// CalendarSync gives caldav the sources of the running calendar and
// reminders addons, each of its own kind; any other addon gets none.
func TestCalendarSyncSources(t *testing.T) {
	database := testDB(t)
	cal := source{&fake{id: "calendar"}, addontest.NewSyncSource(addon.SyncEvents)}
	rem := source{&fake{id: "reminders"}, addontest.NewSyncSource(addon.SyncEvents)}
	notes := source{&fake{id: "notes"}, addontest.NewSyncSource(addon.SyncReminders)}
	caldav := anyFake{fake: &fake{id: "caldav"}, any: []string{"calendar", "reminders"}, caps: []string{addon.CapCalendarSync}}
	probe := &fake{id: "probe"}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, cal, rem, notes, caldav, probe)
	mustApply(t, reg, Change{ID: "calendar"}, Change{ID: "reminders"}, Change{ID: "notes"}, Change{ID: "caldav"}, Change{ID: "probe"})
	h := *caldav.host.Load()
	kinds := func() []addon.SyncKind {
		var out []addon.SyncKind
		for _, s := range h.CalendarSync() {
			out = append(out, s.SyncKind())
		}
		return out
	}
	// reminders says events: left out, never served twice.
	if got := kinds(); !slices.Equal(got, []addon.SyncKind{addon.SyncEvents}) {
		t.Errorf("with a source of the wrong kind: %v", got)
	}
	rem.Kind = addon.SyncReminders
	if got := kinds(); !slices.Equal(got, []addon.SyncKind{addon.SyncEvents, addon.SyncReminders}) {
		t.Errorf("both running: %v", got)
	}
	if got := (*probe.host.Load()).CalendarSync(); len(got) != 0 {
		t.Errorf("an addon not granted the sources got %d", len(got))
	}
	mustApply(t, reg, Change{ID: "calendar", Remove: true})
	if got := kinds(); !slices.Equal(got, []addon.SyncKind{addon.SyncReminders}) {
		t.Errorf("calendar removed: %v", got)
	}
	if _, state := reg.Route("caldav"); state != api.AddonRunning {
		t.Errorf("caldav with reminders still running: %v", state)
	}
}

// Caller marks a request made with a read-only token, and only that one.
func TestCallerMarksAReadOnlyToken(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "probe")
	probe := &fake{id: "probe"}
	reg, _ := newRegistry(t, database, probe)
	if err := reg.Boot(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	h := *probe.host.Load()
	u := store.User{ID: 7, Username: "alex", IsAdmin: true}
	if a, ok := h.Caller(api.ContextWithReadOnlyAPIToken(t.Context(), u)); !ok || !a.ReadOnly || !a.ByToken || a.IsAdmin {
		t.Errorf("a read-only token: %+v %v", a, ok)
	}
	if a, ok := h.Caller(api.ContextWithAPIToken(t.Context(), u)); !ok || a.ReadOnly {
		t.Errorf("a read-write token: %+v %v", a, ok)
	}
	if a, ok := h.Caller(api.ContextWithUser(t.Context(), u)); !ok || a.ReadOnly {
		t.Errorf("a session: %+v %v", a, ok)
	}
}

// The sync generation is drawn once and kept across restarts; a value
// that is not one is replaced, and the one a restore wrote is read as is.
func TestSyncGenerationKeptAcrossRestarts(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "probe")
	boot := func() string {
		t.Helper()
		probe := &fake{id: "probe"}
		reg, _ := newRegistry(t, database, probe)
		if err := reg.Boot(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		defer reg.Stop()
		g, err := (*probe.host.Load()).SyncGeneration(t.Context())
		if err != nil || !api.ValidSyncGeneration(g) {
			t.Fatalf("SyncGeneration = %q, %v", g, err)
		}
		return g
	}
	first := boot()
	if again := boot(); again != first {
		t.Errorf("a restart drew a new generation: %s, then %s", first, again)
	}
	set := func(v string) {
		t.Helper()
		if _, err := database.ExecContext(t.Context(), `UPDATE settings SET value = ? WHERE key = ?`, v, api.SyncGenerationSetting); err != nil {
			t.Fatal(err)
		}
	}
	set("not-one")
	if g := boot(); g == "not-one" {
		t.Error("a value that is not a generation was kept")
	}
	set("0badc0de")
	if g := boot(); g != "0badc0de" {
		t.Errorf("the restored generation was not read: %s", g)
	}
}
