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
