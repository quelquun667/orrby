package convert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/convert/actions"
)

// params are a conversion task's Params: all a run needs to start again.
type params struct {
	Action  string `json:"action"`
	MaxSide int    `json:"maxSide,omitempty"`
}

// The waits of a run while the Tools service is busy (a video preview in
// its only slot): it tries again for about a minute, then fails.
var (
	busyTries = 20
	busyPause = 3 * time.Second
)

// kind runs the conversions.
type kind struct{ a *Addon }

func (k *kind) Kind() string { return Kind }

// taskKey names a task's result for the core: a run after a stop that
// came after the commit finds the file the first run made.
func taskKey(id int64) string { return fmt.Sprintf("task:%d", id) }

// gather reads what Decide needs about nodeID for owner, from fresh reads:
// the node, the rights, the Tools service, and the room left in the quota.
func gather(ctx context.Context, h addon.Host, owner addon.UserID, nodeID string) (addon.Node, Subject, int64, bool, error) {
	n, err := h.Nodes().Get(ctx, owner, nodeID)
	if err != nil {
		return n, Subject{}, 0, false, err
	}
	s := Subject{IsDir: n.IsDir, MIME: n.MIME, Size: n.Size}
	if s.CanRead, err = h.Can(ctx, owner, nodeID, access.View); err != nil {
		return n, s, 0, false, err
	}
	conv := h.Converter()
	s.Tools = conv.Available(ctx)
	if n.IsDir {
		return n, s, 0, false, nil
	}
	// Room checks the right to add a file to the folder, as the core
	// will when it writes (also at the root of a space, which has no id).
	left, limited, err := conv.Room(ctx, owner, nodeID)
	switch {
	case errors.Is(err, addon.ErrForbidden):
		return n, s, 0, false, nil
	case errors.Is(err, addon.ErrToolsUnavailable):
		s.CanWrite, s.Tools = true, false
		return n, s, 0, false, nil
	case err != nil:
		return n, s, 0, false, err
	}
	s.CanWrite = true
	return n, s, left, limited, nil
}

// Run checks again, from fresh reads, that the owner may read the file and
// add one next to it, then converts it (the core checks the rights once
// more around ffmpeg, and in the transaction that creates the file).
func (k *kind) Run(ctx context.Context, t addon.Task, progress func(float64)) (addon.TaskResult, error) {
	h, err := k.a.h()
	if err != nil {
		return addon.TaskResult{}, err
	}
	var p params
	if err := json.Unmarshal(t.Params, &p); err != nil {
		return addon.TaskResult{}, &addon.TaskError{Code: CodeBadOption, Err: err}
	}
	a, ok := actions.Lookup(p.Action)
	if !ok {
		return addon.TaskResult{}, &addon.TaskError{Code: CodeBadOption, Err: fmt.Errorf("unknown action %q", p.Action)}
	}
	o := actions.Options{MaxSide: p.MaxSide}
	n, s, left, limited, err := gather(ctx, h, t.Owner, t.InputNodeID)
	if err != nil {
		return addon.TaskResult{}, taskError(err)
	}
	if code := Decide(s, a.ID, o); code != "" {
		return addon.TaskResult{}, &addon.TaskError{Code: code}
	}
	est := Estimate(a, n.Size)
	if !QuotaAllows(left, limited, est) {
		return addon.TaskResult{}, &addon.TaskError{Code: CodeQuota}
	}
	c := addon.Conversion{
		Owner: t.Owner, NodeID: n.ID, Action: a.ID, MaxSide: o.MaxSide,
		Name: OutputName(n.Name, a), Key: taskKey(t.ID), Estimate: est, Progress: progress,
	}
	for try := 1; ; try++ {
		out, err := h.Converter().Convert(ctx, c)
		if err == nil {
			progress(1)
			return addon.TaskResult{OutputNodeID: out.ID}, nil
		}
		if !errors.Is(err, addon.ErrToolsUnavailable) || try >= busyTries {
			return addon.TaskResult{}, taskError(err)
		}
		select {
		case <-ctx.Done():
			return addon.TaskResult{}, ctx.Err()
		case <-time.After(busyPause):
		}
	}
}

// Cleanup removes the partial output of an interrupted run.
func (k *kind) Cleanup(ctx context.Context, t addon.Task) error {
	h, err := k.a.h()
	if err != nil {
		return err
	}
	return h.Converter().Discard(ctx, taskKey(t.ID))
}

// codeOf is the code an error of the Host is shown with.
func codeOf(err error) string {
	for _, c := range []struct {
		err  error
		code string
	}{
		{addon.ErrNotFound, CodeNotFound},
		{addon.ErrForbidden, CodeForbidden},
		{addon.ErrQuotaExceeded, CodeQuota},
		{addon.ErrDiskFull, CodeDiskFull},
		{addon.ErrTooLarge, CodeTooLarge},
		{addon.ErrTooLong, CodeTooLong},
		{addon.ErrUnsupported, CodeUnsupported},
		{addon.ErrUnreadable, CodeUnreadable},
		{addon.ErrTimedOut, CodeTimeout},
		{addon.ErrToolsUnavailable, CodeToolsMissing},
	} {
		if errors.Is(err, c.err) {
			return c.code
		}
	}
	return ""
}

// taskError wraps err in a TaskError with its code; a cancel and an error
// with no code stay as they are ("failed").
func taskError(err error) error {
	if code := codeOf(err); code != "" && !errors.Is(err, context.Canceled) {
		return &addon.TaskError{Code: code, Err: err}
	}
	return err
}
