package addonhost

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/tasks"
)

// hostTasks is Host.Tasks: the addon's kinds on the core's queue. The addon
// sees neither the queue nor its table, only addon.Tasks.
type hostTasks struct{ h *host }

func (h *host) Tasks() addon.Tasks { return hostTasks{h} }

func (t hostTasks) queue() (TaskQueue, error) {
	if err := t.h.live(); err != nil {
		return nil, err
	}
	if t.h.r.tasks == nil {
		return nil, errNotYet
	}
	return t.h.r.tasks, nil
}

// Register adds a kind named "<addon id>.<name>" to the queue, and keeps
// its name so that the addon's stop removes it.
func (t hostTasks) Register(k addon.TaskKind) error {
	q, err := t.queue()
	if err != nil {
		return err
	}
	name := k.Kind()
	if !strings.HasPrefix(name, t.h.id+".") {
		return fmt.Errorf("addon %s: task kind %q must start with %q", t.h.id, name, t.h.id+".")
	}
	t.h.kmu.Lock()
	defer t.h.kmu.Unlock()
	// Under kmu: a stop that dropped the kinds already refuses new ones.
	if t.h.dropped {
		return addon.ErrStopped
	}
	if err := q.Register(k); err != nil {
		return fmt.Errorf("addon %s: %w", t.h.id, err)
	}
	t.h.kinds = append(t.h.kinds, name)
	return nil
}

// Enqueue queues a task of one of the addon's kinds.
func (t hostTasks) Enqueue(ctx context.Context, r addon.TaskRequest) (int64, error) {
	q, err := t.queue()
	if err != nil {
		return 0, err
	}
	t.h.kmu.Lock()
	own := false
	for _, k := range t.h.kinds {
		own = own || k == r.Kind
	}
	t.h.kmu.Unlock()
	if !own {
		return 0, fmt.Errorf("addon %s: task kind %q is not registered by the addon", t.h.id, r.Kind)
	}
	if err := t.mayQueue(ctx, r); err != nil {
		return 0, err
	}
	task, err := q.Enqueue(ctx, tasks.Request{
		Owner: int64(r.Owner), Kind: r.Kind, InputNodeID: r.InputNodeID, Params: r.Params,
		ByToken: api.RequestIsTokenOf(ctx, int64(r.Owner)),
	})
	switch {
	case err == nil:
		return task.ID, nil
	case errors.Is(err, tasks.ErrTooMany):
		return 0, fmt.Errorf("addon %s: %w", t.h.id, addon.ErrTooManyTasks)
	case errors.Is(err, tasks.ErrUnknownKind):
		// Dropped by a stop since the check above.
		return 0, fmt.Errorf("addon %s: %w", t.h.id, addon.ErrStopped)
	default:
		return 0, fmt.Errorf("addon %s: %w", t.h.id, err)
	}
}

// Room is how many more tasks the account may queue.
func (t hostTasks) Room(ctx context.Context, owner addon.UserID) (int, error) {
	q, err := t.queue()
	if err != nil {
		return 0, err
	}
	return q.Room(ctx, int64(owner))
}

// mayQueue refuses a task the owner could not have asked for: in a request,
// the signed-in account is the owner (an addon never queues work in
// another account's name), and the owner may read the input. The addon
// checks the rest of what its kind needs (write in the target folder).
func (t hostTasks) mayQueue(ctx context.Context, r addon.TaskRequest) error {
	if c, ok := t.h.Caller(ctx); ok && c.ID != r.Owner {
		return fmt.Errorf("addon %s: a task for account %d asked by account %d: %w", t.h.id, r.Owner, c.ID, addon.ErrForbidden)
	}
	if r.InputNodeID == "" {
		return nil
	}
	ok, err := t.h.Can(ctx, r.Owner, r.InputNodeID, access.View)
	if err != nil {
		return fmt.Errorf("addon %s: check the task's input: %w", t.h.id, err)
	}
	if !ok {
		return fmt.Errorf("addon %s: the task's input: %w", t.h.id, addon.ErrNotFound)
	}
	return nil
}

// dropKinds takes the addon's kinds off the queue when it stops: suspended
// while Orrby stops (their tasks wait for the next start), retired
// otherwise (their tasks fail as unavailable). It waits, until ctx ends,
// for their running tasks, whose Cleanup may still use the Host.
func (h *host) dropKinds(ctx context.Context, suspend bool) {
	h.kmu.Lock()
	kinds := h.kinds
	h.kinds, h.dropped = nil, true
	h.kmu.Unlock()
	for _, k := range kinds {
		var err error
		if suspend {
			err = h.r.tasks.Suspend(ctx, k)
		} else {
			err = h.r.tasks.Retire(ctx, k)
		}
		if err != nil {
			h.logger.Error("addon task kind not removed cleanly", "kind", k, "error", err.Error())
		}
	}
}
