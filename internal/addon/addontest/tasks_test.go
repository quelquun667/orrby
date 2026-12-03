package addontest_test

import (
	"context"
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

type echoKind struct{ cleaned int }

func (*echoKind) Kind() string { return "sample.echo" }

func (k *echoKind) Run(_ context.Context, t addon.Task, progress func(float64)) (addon.TaskResult, error) {
	progress(1)
	if string(t.Params) == `{"fail":true}` {
		return addon.TaskResult{}, &addon.TaskError{Code: "too_large"}
	}
	return addon.TaskResult{OutputNodeID: "out-" + t.InputNodeID}, nil
}

func (k *echoKind) Cleanup(context.Context, addon.Task) error { k.cleaned++; return nil }

func TestFakeHostTasks(t *testing.T) {
	h := &addontest.Host{AddonID: "sample",
		Files:    map[string]addon.Node{"a": {ID: "a", Name: "a.txt"}, "b": {ID: "b", Name: "b.txt"}},
		Levels:   map[addon.UserID]map[string]access.Level{1: {"a": access.Read}},
		Accounts: map[addon.UserID]addon.Account{1: {ID: 1}, 2: {ID: 2}},
	}
	k := &echoKind{}
	if err := h.Tasks().Register(k); err != nil {
		t.Fatal(err)
	}
	if err := h.Tasks().Register(k); err == nil {
		t.Error("a kind registered twice")
	}
	ctx := context.Background()
	// As the real Host: an input the owner cannot read, or another caller.
	if _, err := h.Tasks().Enqueue(ctx, addon.TaskRequest{Owner: 1, Kind: "sample.echo", InputNodeID: "b"}); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("unreadable input: %v", err)
	}
	h.CallerID = 2
	if _, err := h.Tasks().Enqueue(ctx, addon.TaskRequest{Owner: 1, Kind: "sample.echo", InputNodeID: "a"}); !errors.Is(err, addon.ErrForbidden) {
		t.Errorf("another caller: %v", err)
	}
	h.CallerID = 0
	ok, err := h.Tasks().Enqueue(ctx, addon.TaskRequest{Owner: 1, Kind: "sample.echo", InputNodeID: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := h.Tasks().Enqueue(ctx, addon.TaskRequest{Owner: 1, Kind: "sample.echo", InputNodeID: "a"}); again != ok {
		t.Errorf("the same task queued twice: %d, %d", ok, again)
	}
	bad, err := h.Tasks().Enqueue(ctx, addon.TaskRequest{Owner: 1, Kind: "sample.echo", Params: []byte(`{"fail":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Tasks().Enqueue(ctx, addon.TaskRequest{Owner: 1, Kind: "sample.other"}); err == nil {
		t.Error("a task of an unregistered kind was queued")
	}
	got := h.RunTasks(ctx)
	if len(got) != 2 || got[0].ID != ok || got[0].State != "done" || got[0].Result.OutputNodeID != "out-a" || got[0].Progress != 1 {
		t.Fatalf("first task: %+v", got)
	}
	if got[1].ID != bad || got[1].State != "failed" || addon.TaskErrorCode(got[1].Err) != "too_large" || k.cleaned != 1 {
		t.Errorf("second task: %+v, cleaned %d", got[1], k.cleaned)
	}
	h.Stop()
	if _, err := h.Tasks().Enqueue(ctx, addon.TaskRequest{Owner: 1, Kind: "sample.echo"}); !errors.Is(err, addon.ErrStopped) {
		t.Errorf("enqueue after Stop: %v", err)
	}
}
