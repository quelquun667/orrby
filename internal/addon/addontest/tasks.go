package addontest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

// FakeTask is a task of the fake Host's queue.
type FakeTask struct {
	addon.Task
	// State is "queued", "done" or "failed".
	State    string
	Result   addon.TaskResult
	Err      error
	Progress float64
	// Cleanups counts the calls of the kind's Cleanup.
	Cleanups int
}

// Tasks returns an in-memory queue: Register keeps the kinds, Enqueue
// keeps the tasks, and RunTasks runs them when the test says so.
func (h *Host) Tasks() addon.Tasks { return fakeTasks{h} }

type fakeTasks struct{ h *Host }

func (f fakeTasks) Register(k addon.TaskKind) error {
	h := f.h
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return addon.ErrStopped
	}
	name := k.Kind()
	if !strings.HasPrefix(name, h.AddonID+".") {
		return fmt.Errorf("addontest: task kind %q must start with %q", name, h.AddonID+".")
	}
	if h.kinds[name] != nil {
		return fmt.Errorf("addontest: task kind %q registered twice", name)
	}
	if h.kinds == nil {
		h.kinds = map[string]addon.TaskKind{}
	}
	h.kinds[name] = k
	return nil
}

func (f fakeTasks) Enqueue(_ context.Context, r addon.TaskRequest) (int64, error) {
	h := f.h
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return 0, addon.ErrStopped
	}
	if h.kinds[r.Kind] == nil {
		return 0, fmt.Errorf("addontest: task kind %q is not registered", r.Kind)
	}
	// As the real Host: never for another account than the caller, and
	// only on an input the owner may read.
	if c, ok := h.Accounts[h.CallerID]; ok && h.CallerID != 0 && c.ID != r.Owner {
		return 0, fmt.Errorf("addontest: a task for account %d asked by %d: %w", r.Owner, c.ID, addon.ErrForbidden)
	}
	if r.InputNodeID != "" && !access.Allows(h.level(r.Owner, r.InputNodeID), access.View) {
		return 0, fmt.Errorf("addontest: the task's input: %w", addon.ErrNotFound)
	}
	params := r.Params
	if len(params) == 0 {
		params = []byte("{}")
	}
	if len(params) > 4096 || !json.Valid(params) {
		return 0, errors.New("addontest: invalid task params")
	}
	for _, t := range h.tasks {
		if t.State == "queued" && t.Owner == r.Owner && t.Kind == r.Kind &&
			t.InputNodeID == r.InputNodeID && string(t.Params) == string(params) {
			return t.ID, nil
		}
	}
	h.nextID++
	h.tasks = append(h.tasks, &FakeTask{State: "queued", Task: addon.Task{
		ID: h.nextID, Owner: r.Owner, Kind: r.Kind, InputNodeID: r.InputNodeID, Params: slices.Clone(params),
	}})
	return h.nextID, nil
}

// Room is MaxTasks (100 when 0) less the owner's queued and running tasks.
func (f fakeTasks) Room(_ context.Context, owner addon.UserID) (int, error) {
	h := f.h
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return 0, addon.ErrStopped
	}
	limit := h.MaxTasks
	if limit == 0 {
		limit = 100
	}
	for _, t := range h.tasks {
		if t.Owner == owner && (t.State == "queued" || t.State == "running") {
			limit--
		}
	}
	return max(0, limit), nil
}

// QueuedTasks returns every task Enqueue kept, in order, with how it ended.
func (h *Host) QueuedTasks() []FakeTask {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]FakeTask, 0, len(h.tasks))
	for _, t := range h.tasks {
		out = append(out, *t)
	}
	return out
}

// RunTasks runs the queued tasks one after the other, as the core's queue
// would (Cleanup after a failure), and returns them as QueuedTasks does.
func (h *Host) RunTasks(ctx context.Context) []FakeTask {
	for {
		h.mu.Lock()
		var next *FakeTask
		for _, t := range h.tasks {
			if t.State == "queued" {
				next = t
				break
			}
		}
		var kind addon.TaskKind
		if next != nil {
			next.Attempt++
			kind = h.kinds[next.Kind]
		}
		h.mu.Unlock()
		if next == nil {
			return h.QueuedTasks()
		}
		res, err := kind.Run(ctx, next.Task, func(p float64) {
			h.mu.Lock()
			next.Progress = p
			h.mu.Unlock()
		})
		cleanups := 0
		if err != nil {
			_ = kind.Cleanup(ctx, next.Task)
			cleanups = 1
		}
		h.mu.Lock()
		next.Result, next.Err, next.Cleanups = res, err, next.Cleanups+cleanups
		next.State = "done"
		if err != nil {
			next.State = "failed"
		}
		h.mu.Unlock()
	}
}
