package api

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/tasks"
)

func TestCopySync(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		files int
		bytes int64
		want  bool
	}{
		{0, 0, true}, {100, 128 << 20, true}, {101, 1, false}, {1, 128<<20 + 1, false}, {100, 0, true}, {1, 128 << 20, true},
	} {
		if got := copySync(c.files, c.bytes); got != c.want {
			t.Errorf("copySync(%d, %d) = %v, want %v", c.files, c.bytes, got, c.want)
		}
	}
}

func TestCheckCopyTarget(t *testing.T) {
	t.Parallel()
	n := func(id string) store.Node { return store.Node{ID: id, IsDir: true} }
	srcs := []store.Node{n("a"), n("b"), n("docs"), n("c"), n("d")}
	// Docs/Work/Deep: the target is two levels under the 3rd source.
	if err := checkCopyTarget(srcs, []store.Node{n("docs"), n("work"), n("deep")}); !errors.Is(err, errInsideSource) {
		t.Errorf("under a source: %v, want inside_source", err)
	}
	if err := checkCopyTarget(srcs, []store.Node{n("x"), n("docs")}); !errors.Is(err, errInsideSource) {
		t.Errorf("a source as target: %v", err)
	}
	if err := checkCopyTarget(srcs, []store.Node{n("x"), n("y")}); err != nil {
		t.Errorf("elsewhere: %v", err)
	}
	if err := checkCopyTarget(srcs, nil); err != nil {
		t.Errorf("the root: %v", err)
	}
}

func TestCopyChoice(t *testing.T) {
	t.Parallel()
	src := store.Node{ID: "src", Name: "a.txt"}
	other := &conflictJSON{ID: "other", Name: "a.txt"}
	for _, c := range []struct {
		name   string
		taken  *conflictJSON
		asked  map[string]string
		choice string
		ask    bool
	}{
		{"free", nil, nil, "", false},
		{"itself, asked replace", &conflictJSON{ID: "src"}, map[string]string{"src": moveReplace}, moveKeepBoth, false},
		{"another, no choice", other, nil, "", true},
		{"another, replace", other, map[string]string{"src": moveReplace}, moveReplace, false},
		{"hidden, keep both", &conflictJSON{Name: "a.txt"}, map[string]string{"src": moveKeepBoth}, moveKeepBoth, false},
		{"hidden, no choice", &conflictJSON{Name: "a.txt"}, map[string]string{"zz": moveKeepBoth}, "", true},
	} {
		choice, ask := copyChoice(src, c.taken, c.asked)
		if choice != c.choice || ask != c.ask {
			t.Errorf("%s: (%q, %v), want (%q, %v)", c.name, choice, ask, c.choice, c.ask)
		}
	}
}

// 80 ids of 36 characters, every one to replace, fit in a task's params.
func TestCopyParamsAtTheCap(t *testing.T) {
	t.Parallel()
	req := copyRequest{SpaceID: 1 << 40, OnConflict: map[string]string{}}
	parent := uuid.NewString()
	req.ParentID = &parent
	for i := range maxCopyIDs {
		id := uuid.NewString()
		req.IDs = append(req.IDs, id)
		req.OnConflict[id] = []string{moveReplace, moveKeepBoth}[i%2]
	}
	b, err := encodeCopyParams(copyParamsOf(req))
	if err != nil || len(b) > tasks.MaxParams {
		t.Fatalf("%d bytes, %v", len(b), err)
	}
	p, err := decodeCopyParams(b)
	if err != nil {
		t.Fatal(err)
	}
	back := p.request()
	if fmt.Sprint(back.IDs) != fmt.Sprint(req.IDs) || *back.ParentID != parent || back.SpaceID != req.SpaceID ||
		fmt.Sprint(back.OnConflict) != fmt.Sprint(req.OnConflict) {
		t.Errorf("the params do not give the request back")
	}
	if _, err := decodeCopyParams([]byte(`{"ids":["a"],"space":1,"r":[3]}`)); err == nil {
		t.Error("a choice out of range was read")
	}
	if _, err := decodeCopyParams([]byte(`{"ids":["a","a"],"space":1}`)); err == nil {
		t.Error("an id twice was read")
	}
}

func TestCopyProgress(t *testing.T) {
	t.Parallel()
	if p := copyProgress(0, 5000, 0, 10000); p != 0.5 {
		t.Errorf("half of 10,000 empty files = %v, want 0.5", p)
	}
	if p := copyProgress(10, 1, 0, 0); p != 0 {
		t.Errorf("nothing planned = %v", p)
	}
	if p := copyProgress(1<<30, 3, 1<<20, 2); p != 1 {
		t.Errorf("past the plan = %v, want 1", p)
	}
	if p := copyProgress(1<<20, 1, 2<<20, 2); p != 0.5 {
		t.Errorf("half = %v", p)
	}
}

// A failed read of the access is an error, never a source let through.
func TestCopySourceReadErrorRefuses(t *testing.T) {
	f := newFilesTest(t)
	f.addFile("a", f.alexSpace, "", "a.txt", "aaa")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	na, err := copySource(ctx, f.srv.q, f.alex, "a")
	if err == nil {
		t.Fatalf("a cancelled read gave %+v without an error", na.Node)
	}
	if errors.Is(err, errNodeNotFound) || errors.Is(err, errForbidden) {
		t.Errorf("a read error answered as a decision: %v", err)
	}
}
