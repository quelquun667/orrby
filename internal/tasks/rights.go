package tasks

// The states of a task (tasks.state).
const (
	StateQueued    = "queued"
	StateRunning   = "running"
	StateDone      = "done"
	StateFailed    = "failed"
	StateCancelled = "cancelled"
)

// Viewer is the account that asks.
type Viewer struct {
	ID    int64
	Admin bool
	// Token: the request is made with an API token (a retry then marks the
	// task by_token, migration 00033).
	Token bool
}

// Rights is what a viewer may do with a task.
type Rights struct {
	// See: the task shows in the viewer's list and its details are
	// answered. Only its owner sees a task, administrators included: no
	// route shows the task of another account.
	See bool
	// Cancel: the task is queued or running, and the viewer owns it or is
	// an administrator (who may stop the work of anyone, without seeing it).
	Cancel bool
	// Retry: the task failed, and the viewer owns it.
	Retry bool
}

// Decide says what viewer may do with a task of owner in state. It is the
// only place that decides it; the API only plugs it in.
func Decide(viewer Viewer, owner int64, state string) Rights {
	own := viewer.ID != 0 && viewer.ID == owner
	active := state == StateQueued || state == StateRunning
	return Rights{
		See:    own,
		Cancel: active && (own || viewer.Admin),
		Retry:  own && state == StateFailed,
	}
}
