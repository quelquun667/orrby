package api

import (
	"context"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/tasks"
)

// gatedKind is a task kind whose run waits for its gate, then reads the
// owner's level on its input the way an addon's Host.Can does (NodeLevel),
// and hands the answer to the test.
type gatedKind struct {
	srv  *Server
	gate chan struct{}
	seen chan gatedSeen
}

type gatedSeen struct {
	task int64
	ok   bool
}

func (*gatedKind) Kind() string { return "conv.check" }

func (k *gatedKind) Run(ctx context.Context, t addon.Task, _ func(float64)) (addon.TaskResult, error) {
	<-k.gate
	_, _, ok, err := k.srv.NodeLevel(ctx, int64(t.Owner), t.InputNodeID)
	k.seen <- gatedSeen{task: t.ID, ok: ok}
	return addon.TaskResult{}, err
}

func (*gatedKind) Cleanup(context.Context, addon.Task) error { return nil }

// A task asked for with an administrator's API token keeps it (tasks.by_token,
// migration 00033): its run, after the request is gone, checks the rights
// again without the source `admin`. The entry that gave the access at the
// request is taken away before the run: the token's task then finds
// nothing, where the same task asked with the session still reaches the
// file as an administrator (#276, owner's decision, 2026-11-25).
func TestAdminTokenTaskRunRechecksWithoutAdmin(t *testing.T) {
	f, session, token := teamAdminCtx(t)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
		VALUES (200, NULL, 'user', ?, 'read')`, f.admin.ID)
	if _, _, ok, err := f.srv.NodeLevel(token, f.admin.ID, "tdoc"); err != nil || !ok {
		t.Fatalf("token with an entry: ok %v, %v; want access", ok, err)
	}

	k := &gatedKind{srv: f.srv, gate: make(chan struct{}), seen: make(chan gatedSeen, 2)}
	q := tasks.New(tasks.Options{DB: f.db, Limit: 2})
	if err := q.Register(k); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	worked := make(chan struct{})
	go func() { q.Work(ctx); close(worked) }()
	t.Cleanup(func() { cancel(); <-worked })

	ask := func(c context.Context, params string) int64 {
		task, err := q.Enqueue(c, tasks.Request{Owner: f.admin.ID, Kind: k.Kind(), InputNodeID: "tdoc",
			Params: []byte(params), ByToken: RequestIsTokenOf(c, f.admin.ID)})
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	byToken := ask(token, `{"n":1}`)
	bySession := ask(session, `{"n":2}`)
	if n := f.count(`SELECT count(*) FROM tasks WHERE by_token = 1`); n != 1 {
		t.Fatalf("%d tasks marked by_token, want 1", n)
	}

	f.exec(`DELETE FROM acl_entries WHERE space_id = 200 AND principal_type = 'user' AND principal_id = ?`, f.admin.ID)
	close(k.gate)
	got := map[int64]bool{}
	for range 2 {
		select {
		case s := <-k.seen:
			got[s.task] = s.ok
		case <-time.After(5 * time.Second):
			t.Fatal("the tasks did not run")
		}
	}
	if got[byToken] {
		t.Error("the token's task reached the file through the source admin once its entry was gone")
	}
	if !got[bySession] {
		t.Error("the session's task lost the administrator's access")
	}
}
