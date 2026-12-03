package addonhost

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

// While a Start that overran its time still runs, the addon is not erased
// and nothing changes; once it returned (and the addon was stopped), the
// erase goes through.
func TestApplyWaitsForAStartThatOverranItsTime(t *testing.T) {
	database := testDB(t)
	release := make(chan struct{})
	slow := &fake{id: "slow", migrations: items("slow", ""), start: func(context.Context, addon.Host) error {
		<-release
		return nil
	}}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, slow)
	reg.start = 50 * time.Millisecond
	out := mustApply(t, reg, Change{ID: "slow"})
	if out.Results[0].State != api.AddonInError {
		t.Fatalf("a Start that overran: %+v", out)
	}
	erase := Plan{Changes: []Change{{ID: "slow", Remove: true, Erase: true}}}
	if _, err := reg.Apply(t.Context(), erase); !errors.Is(err, errSettling) {
		t.Fatalf("erase while Start runs: %v", err)
	}
	if !tableExists(t, database, "a_slow_items") || addonRow(t, database, "slow") != "added" {
		t.Fatal("a refused erase changed something")
	}
	if _, state := reg.Route("slow"); state != api.AddonInError {
		t.Fatalf("a refused erase changed the state: %v", state)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := reg.Apply(t.Context(), erase)
		if err == nil {
			break
		}
		if !errors.Is(err, errSettling) || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	if slow.stopped.Load() != 1 || tableExists(t, database, "a_slow_items") {
		t.Fatalf("after the erase: stopped %d, table %v", slow.stopped.Load(), tableExists(t, database, "a_slow_items"))
	}
}
