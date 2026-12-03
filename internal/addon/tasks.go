package addon

import (
	"context"
	"errors"
)

// ErrTooManyTasks: Tasks.Enqueue refused a task, as the account already has
// too many tasks queued or running (100). The addon answers 429.
var ErrTooManyTasks = errors.New("addon: too many tasks queued or running for this account")

// Tasks is the addon's door to the core's task queue: it never sees the
// queue nor its table. The kinds an addon registers are removed when it
// stops: while Orrby stops, their tasks wait for the next start; when the
// addon is removed, stopped or put in error, their queued and running tasks
// fail with the code "unavailable" (a running one is cancelled and cleaned
// up first), and may be retried once the addon runs again.
type Tasks interface {
	// Register adds a kind, whose name starts with the addon's id and a
	// dot ("convert.image"). An addon registers its kinds in Start; a kind
	// registered twice is refused.
	Register(k TaskKind) error
	// Enqueue queues a task of a kind the addon registered and returns its
	// id; the same task (owner, kind, input, params) already queued or
	// running is returned instead of a second one. The addon checks what
	// the owner may do first. The Host only refuses a task for another
	// account than the signed-in one of a request (ErrForbidden), and one
	// whose input the owner may not read (ErrNotFound). Other errors:
	// ErrTooManyTasks, ErrStopped (the addon stops), or a plain error for
	// an unknown kind or invalid params (JSON object of at most 4096
	// bytes).
	Enqueue(ctx context.Context, r TaskRequest) (int64, error)
	// Room is how many more tasks the account may queue now, of every
	// kind: a selection that does not fit is refused as a whole
	// (ErrTooManyTasks) before its first task, instead of half queued.
	// Two requests at the same moment may still both pass it; Enqueue
	// keeps the cap.
	Room(ctx context.Context, owner UserID) (int, error)
}

// TaskRequest asks for a task.
type TaskRequest struct {
	// Owner is the account that asked: the task shows in its Activity
	// panel, and only it may retry it.
	Owner UserID
	// Kind is the name of a kind the addon registered.
	Kind string
	// InputNodeID is the file or folder the task works on ("" for none).
	InputNodeID string
	// Params are the kind's options (JSON; nil: {}), handed back to Run
	// and Cleanup in Task.Params: all a run needs to start again from the
	// beginning after a stop or a retry. Never a secret (a password, a
	// token): they are stored as they are, and kept 7 days after the end.
	Params []byte
}

// TaskKind is a sort of task the core's queue runs (internal/tasks, #228):
// long work a person asked for, shown with its progress in the web app's
// Activity panel. A kind is registered once (Tasks.Register); the queue
// does the rest: at most ORRBY_HEAVY_JOBS tasks at once, each in a
// heavy-job slot it takes for the kind (a kind never takes one itself),
// fair between accounts, cancel, retry, restart after a stop, and the
// 7-day purge.
type TaskKind interface {
	// Kind is the kind's name, stored with each task: "<addon id>.<name>"
	// ("convert.image"), lowercase letters, digits, '.', '-' and '_', at
	// most 64 bytes. It never changes once released.
	Kind() string
	// Run does the work, calling progress with a fraction from 0 to 1
	// (cheap: the queue keeps it in memory). It stops soon after ctx ends:
	// a cancel, Orrby stopping (the task then runs again from its start
	// at the next boot) or the addon's removal. A Run that ignores ctx
	// keeps its heavy-job slot until it returns: nothing takes it back.
	//
	// Run checks the rights again with Host.Can before it writes: the
	// owner may still read the input and write where the output goes. A
	// retry and the run after a stop call Run without the addon's routes,
	// maybe days after Enqueue, when the owner's access may have changed.
	//
	// An error is shown to the owner by its code: wrap it in a *TaskError;
	// any other error shows as "failed".
	Run(ctx context.Context, t Task, progress func(float64)) (TaskResult, error)
	// Cleanup removes what a run wrote that must not stay: called after a
	// run that was cancelled or failed, and before a run that follows one a
	// stop interrupted. It must be safe to call again, and when the run
	// wrote nothing. When it fails before a run, the run does not happen:
	// the task fails with the code "cleanup", and may be retried.
	Cleanup(ctx context.Context, t Task) error
}

// Task is a task as its kind sees it.
type Task struct {
	ID    int64
	Owner UserID
	Kind  string
	// InputNodeID is the file or folder the task works on ("" for none).
	InputNodeID string
	// Params are the kind's options, as given to Enqueue (JSON).
	Params []byte
	// Attempt counts the starts, this one included (1 for the first).
	Attempt int
}

// TaskResult is what a run that succeeded made.
type TaskResult struct {
	// OutputNodeID is the file it made ("" for none): "Show" in the
	// Activity panel opens its folder with it highlighted.
	OutputNodeID string
}

// TaskError is a failure with a code the web app translates
// ("too_large", "unreadable"): lowercase letters, digits and '_', at most
// 32 bytes; another code shows as "failed".
type TaskError struct {
	Code string
	Err  error
}

// Error returns the code and the cause.
func (e *TaskError) Error() string {
	if e.Err == nil {
		return "task failed: " + e.Code
	}
	return "task failed: " + e.Code + ": " + e.Err.Error()
}

// Unwrap returns the cause.
func (e *TaskError) Unwrap() error { return e.Err }

// TaskErrorCode returns the code of err for the owner: the code of a
// *TaskError when it is well formed, otherwise "failed".
func TaskErrorCode(err error) string {
	var te *TaskError
	if errors.As(err, &te) && validTaskCode(te.Code) {
		return te.Code
	}
	return "failed"
}

func validTaskCode(c string) bool {
	if c == "" || len(c) > 32 {
		return false
	}
	for _, r := range c {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}
