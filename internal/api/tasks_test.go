package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
	"github.com/quelquun667/orrby/internal/tasks"
)

// echoKind is a task kind for the tests only: it answers the verdict the
// test sends (an output node id, or a failure).
type echoKind struct{ verdicts chan error }

type outputErr string

func (o outputErr) Error() string { return string(o) }

func (echoKind) Kind() string { return "test.echo" }

func (k echoKind) Run(ctx context.Context, t addon.Task, progress func(float64)) (addon.TaskResult, error) {
	progress(0.25)
	select {
	case err := <-k.verdicts:
		var out outputErr
		if errors.As(err, &out) {
			return addon.TaskResult{OutputNodeID: string(out)}, nil
		}
		return addon.TaskResult{}, err
	case <-ctx.Done():
		return addon.TaskResult{}, ctx.Err()
	}
}

func (echoKind) Cleanup(context.Context, addon.Task) error { return nil }

type tasksList struct {
	Tasks []struct {
		ID        int64   `json:"id"`
		State     string  `json:"state"`
		Progress  float64 `json:"progress"`
		ErrorCode *string `json:"errorCode"`
		Input     *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"input"`
		Output *struct {
			ID       string  `json:"id"`
			ParentID *string `json:"parentId"`
			SpaceID  int64   `json:"spaceId"`
		} `json:"output"`
	} `json:"tasks"`
	Cursor int64 `json:"cursor"`
}

func TestTaskRoutes(t *testing.T) {
	e := newEnv(t)
	root := e.setupAdmin()
	alexID := e.createUser(root, "alex", false)
	e.createUser(root, "sam", false)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))
	sam := sessionCookieOf(t, e.login("sam", userPassword, false))
	kind := echoKind{verdicts: make(chan error, 1)}
	q := e.srv.Tasks()
	if err := q.Register(kind); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { e.srv.TaskWorker(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	var space int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT id FROM spaces WHERE owner_id = ?`, alexID).Scan(&space); err != nil {
		t.Fatal(err)
	}
	in := e.putFile(space, "photo.png", []byte("png"))
	out := e.putFile(space, "photo.webp", []byte("webp"))
	task, err := q.Enqueue(t.Context(), tasks.Request{Owner: alexID, Kind: "test.echo", InputNodeID: in})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/tasks/" + strconv.FormatInt(task.ID, 10)
	list := func(c *http.Cookie, query string) tasksList {
		t.Helper()
		rec := e.do(http.MethodGet, "/api/v1/tasks"+query, nil, withCookie(c))
		wantStatus(t, rec, http.StatusOK)
		return decodeAs[tasksList](t, rec)
	}
	schedtest.Eventually(t, "the task runs", func() bool {
		l := list(alex, "")
		return len(l.Tasks) == 1 && l.Tasks[0].State == tasks.StateRunning && l.Tasks[0].Progress == 0.25
	})
	if l := list(alex, ""); l.Tasks[0].Input == nil || l.Tasks[0].Input.Name != "photo.png" {
		t.Errorf("input: %+v", l.Tasks[0].Input)
	}
	// No route shows it to another account, administrators included.
	for _, c := range []*http.Cookie{sam, root} {
		if l := list(c, ""); len(l.Tasks) != 0 {
			t.Errorf("another account lists %d tasks", len(l.Tasks))
		}
	}
	wantStatus(t, e.do(http.MethodPost, path+"/cancel", nil, withCookie(sam)), http.StatusNotFound)
	wantStatus(t, e.do(http.MethodPost, path+"/retry", nil, withCookie(root)), http.StatusNotFound)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/tasks", nil), http.StatusUnauthorized)
	// Writes need the same origin (CSRF), like every other write.
	wantStatus(t, e.do(http.MethodPost, path+"/cancel", nil, withCookie(alex), withHeader("Origin", "https://evil.example")), http.StatusForbidden)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/tasks?since=x", nil, withCookie(alex)), http.StatusUnprocessableEntity)

	// Fails, then retried by its owner, then done with an output.
	kind.verdicts <- &addon.TaskError{Code: "too_large"}
	schedtest.Eventually(t, "the failure", func() bool {
		l := list(alex, "")
		return l.Tasks[0].State == tasks.StateFailed && l.Tasks[0].ErrorCode != nil && *l.Tasks[0].ErrorCode == "too_large"
	})
	cursor := list(alex, "").Cursor
	wantStatus(t, e.do(http.MethodPost, path+"/cancel", nil, withCookie(alex)), http.StatusConflict)
	wantStatus(t, e.do(http.MethodPost, path+"/retry", nil, withCookie(alex)), http.StatusOK)
	if l := list(alex, "?since="+strconv.FormatInt(cursor, 10)); len(l.Tasks) != 1 {
		t.Errorf("since the cursor: %d tasks, want the retried one", len(l.Tasks))
	}
	kind.verdicts <- outputErr(out)
	schedtest.Eventually(t, "the result", func() bool {
		l := list(alex, "")
		return l.Tasks[0].State == tasks.StateDone && l.Tasks[0].Output != nil
	})
	if o := list(alex, "").Tasks[0].Output; o.ID != out || o.SpaceID != space {
		t.Errorf("output: %+v", o)
	}
	// An output in the trash shows no link.
	e.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = ?`, out)
	if o := list(alex, "").Tasks[0].Output; o != nil {
		t.Errorf("output in the trash: %+v", o)
	}

	// An administrator cancels the task of another account; nobody else.
	again, err := q.Enqueue(t.Context(), tasks.Request{Owner: alexID, Kind: "test.echo", InputNodeID: in})
	if err != nil {
		t.Fatal(err)
	}
	againPath := "/api/v1/tasks/" + strconv.FormatInt(again.ID, 10)
	wantStatus(t, e.do(http.MethodPost, againPath+"/cancel", nil, withCookie(sam)), http.StatusNotFound)
	wantStatus(t, e.do(http.MethodPost, againPath+"/cancel", nil, withCookie(root)), http.StatusNoContent)
	schedtest.Eventually(t, "the cancel", func() bool {
		l := list(alex, "")
		return l.Tasks[0].ID == again.ID && l.Tasks[0].State == tasks.StateCancelled
	})
	wantStatus(t, e.do(http.MethodPost, "/api/v1/tasks/nope/cancel", nil, withCookie(alex)), http.StatusNotFound)
}

// A task's input that its owner can no longer read shows as null: access
// taken away, a hidden folder without access, the trash. Only the file
// still readable shows.
func TestTaskInputHiddenWhenUnreadable(t *testing.T) {
	f := newFilesTest(t)
	f.newTeamSpace()
	f.addFile("visible", 200, "", "visible.png", "png")
	f.addNode("shut", 200, "", "Shut", true)
	f.cutInheritance("shut")
	f.addFile("noAccess", 200, "shut", "no-access.png", "png")
	f.addNode("masked", 200, "", "Masked", true)
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = 'masked'`)
	f.addFile("inMasked", 200, "masked", "in-masked.png", "png")
	f.addFile("trashed", 200, "", "trashed.png", "png")
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'trashed'`)
	for _, in := range []string{"visible", "noAccess", "inMasked", "trashed"} {
		f.exec(`INSERT INTO tasks (owner_id, kind, input_node_id, output_node_id, state, created_at, updated_at, finished_at)
			VALUES (?, 'test.echo', ?, ?, 'done', 1, 1, 1)`, f.alex.ID, in, in)
	}
	rec := f.do(http.MethodGet, "/api/v1/tasks", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	l := decodeAs[tasksList](t, rec)
	if len(l.Tasks) != 4 {
		t.Fatalf("%d tasks, want 4", len(l.Tasks))
	}
	shown := 0
	for _, task := range l.Tasks {
		switch {
		case task.Input == nil && task.Output == nil:
		case task.Input != nil && task.Input.ID == "visible" && task.Output != nil && task.Output.ID == "visible":
			shown++
		default:
			t.Errorf("task %d shows %+v / %+v", task.ID, task.Input, task.Output)
		}
	}
	if shown != 1 {
		t.Errorf("the readable input shown %d times, want 1", shown)
	}
}
