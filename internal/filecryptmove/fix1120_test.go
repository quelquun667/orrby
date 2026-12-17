package filecryptmove

import (
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// The screen sends the row's problems count (every kind, a missing key
// included): Approve takes that count, and refuses the unapproved kinds
// alone.
func TestApproveCountsMissing(t *testing.T) {
	v := newEnv(t)
	v.start(filecrypt.StateEncrypting) // empty: on
	p := randBytes(70_000)
	s := v.sealed(p)
	v.node("d-damaged", p, s[:filecrypt.PayloadStart+5], true)
	v.node("d-missing", randBytes(100), nil, true)
	ok := randBytes(100)
	v.node("d-ok", ok, v.sealed(ok), true)
	v.start(filecrypt.StateDecrypting)
	r := v.run(pausedFor("problems"))
	if r.ProblemsCount != 2 {
		t.Fatalf("problems_count %d, want 2: %v", r.ProblemsCount, v.problems())
	}
	if err := v.e.Approve(v.ctx, 1); !errors.Is(err, ErrProblemsChanged) {
		t.Fatalf("Approve(the damaged one only) = %v, want ErrProblemsChanged", err)
	}
	if err := v.e.Approve(v.ctx, r.ProblemsCount); err != nil {
		t.Fatalf("Approve(%d, as the screen shows) = %v", r.ProblemsCount, err)
	}
	v.run(in("off"))
}

// A key in the delete queue without its object is only announced (V4
// point 4): it is not missing.
func TestQueuedKeyNotMissing(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.exec(`INSERT INTO pending_blob_deletes (object_key, since) VALUES ('thumbs/q-1', 1)`)
	v.start(filecrypt.StateEncrypting)
	r := v.run(in("on"))
	if r.ProblemsCount != 0 {
		t.Fatalf("problems_count %d: %v", r.ProblemsCount, v.problems())
	}
}

// A key noted missing in a round, gone (or queued) by the last tour,
// leaves the problems: the pass ends without it.
func TestLastTourDropsGoneMissing(t *testing.T) {
	for _, c := range []struct {
		name, then string
	}{
		{"gone", `DELETE FROM nodes WHERE object_key = 'm-1'`},
		{"queued", `INSERT INTO pending_blob_deletes (object_key, since) VALUES ('m-1', 1)`},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := newEnv(t)
			v.file("k-1", 10)
			v.node("m-1", randBytes(100), nil, true)
			var once bool
			v.e.at = func(step, _ string) bool {
				if step == "finish" && !once {
					once = true
					if n := len(v.problems()); n != 1 {
						t.Errorf("before the last tour: %d problems, want the missing one", n)
					}
					v.exec(c.then)
				}
				return false
			}
			v.start(filecrypt.StateEncrypting)
			r := v.run(in("on"))
			if r.ProblemsCount != 0 || len(v.problems()) != 0 {
				t.Fatalf("problems_count %d: %v", r.ProblemsCount, v.problems())
			}
		})
	}
}
