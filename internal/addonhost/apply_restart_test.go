package addonhost

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

// An addon whose Start failed once its migrations ran is in error, its
// tables kept; adding it again, the cause gone, starts it again (goose goes
// on from the version it reached), and adding it once it runs does nothing.
func TestApplyAddStartsAnAddonInErrorAgain(t *testing.T) {
	database := testDB(t)
	var broken atomic.Bool
	broken.Store(true)
	f := &fake{id: "items", migrations: items("items", ""), start: func(context.Context, addon.Host) error {
		if broken.Load() {
			return errors.New("not today")
		}
		return nil
	}}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, f)

	out := mustApply(t, reg, Change{ID: "items"})
	if !out.Results[0].Changed || out.Results[0].State != api.AddonInError || !tableExists(t, database, "a_items_items") {
		t.Fatalf("first add: %+v", out)
	}
	broken.Store(false)
	out = mustApply(t, reg, Change{ID: "items"})
	if !out.Results[0].Changed || out.Results[0].State != api.AddonRunning || out.Backup == "" || f.started.Load() != 2 {
		t.Fatalf("add of the addon in error: %+v, started %d", out, f.started.Load())
	}
	if _, state := reg.Route("items"); state != api.AddonRunning || lastError(t, database, "items").Valid {
		t.Fatalf("after the restart: %v, last error %v", state, lastError(t, database, "items"))
	}
	out = mustApply(t, reg, Change{ID: "items"})
	if out.Results[0].Changed || f.started.Load() != 2 {
		t.Fatalf("adding a running addon changed something: %+v", out)
	}
}

// A plan that lists an addon before the one it requires starts the required
// one first; the results follow the order the changes ran in.
func TestApplyAddsTheRequiredAddonsFirst(t *testing.T) {
	database := testDB(t)
	base := &fake{id: "base"}
	dep := &fake{id: "dep", requires: []string{"base"}}
	top := &fake{id: "top", requires: []string{"dep"}}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, base, dep, top)

	out := mustApply(t, reg, Change{ID: "top"}, Change{ID: "dep"}, Change{ID: "base"})
	var got []string
	for _, r := range out.Results {
		got = append(got, r.ID)
		if r.State != api.AddonRunning {
			t.Errorf("%s is %v", r.ID, r.State)
		}
	}
	if len(got) != 3 || got[0] != "base" || got[1] != "dep" || got[2] != "top" {
		t.Fatalf("ran in the order %v, want base, dep, top", got)
	}
}

// An addon put in error because the one it requires was removed starts
// again when the plan adds both back, in any order.
func TestApplyAddsBackADependentPutInError(t *testing.T) {
	database := testDB(t)
	base := &fake{id: "base"}
	dep := &fake{id: "dep", requires: []string{"base"}}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, base, dep)
	mustApply(t, reg, Change{ID: "base"}, Change{ID: "dep"})
	mustApply(t, reg, Change{ID: "base", Remove: true})
	if _, state := reg.Route("dep"); state != api.AddonInError {
		t.Fatalf("dep after removing base: %v", state)
	}

	mustApply(t, reg, Change{ID: "dep"}, Change{ID: "base"})
	for _, id := range []string{"base", "dep"} {
		if _, state := reg.Route(id); state != api.AddonRunning {
			t.Fatalf("%s is %v", id, state)
		}
	}
	if dep.started.Load() != 2 || dep.stopped.Load() != 1 {
		t.Fatalf("dep started %d, stopped %d", dep.started.Load(), dep.stopped.Load())
	}
}
