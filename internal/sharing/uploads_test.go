package sharing

import (
	"errors"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/reserve"
)

func TestMayReserve(t *testing.T) {
	cases := []struct {
		name           string
		inProgress     int
		linkOwed, want int64
		free           uint64
		err            error
	}{
		{"room", 0, 0, 50, 100, nil},
		{"exactly half", 3, 20, 30, 100, nil},
		{"one byte over half", 3, 20, 31, 100, ErrNoRoom},
		{"alone over half", 0, 0, 51, 100, ErrNoRoom},
		{"the link holds half already", 1, 50, 0, 100, nil},
		{"the link holds more than half", 1, 60, 0, 100, ErrNoRoom},
		{"nine in progress", MaxUploadsInProgress - 1, 0, 1, 100, nil},
		{"ten in progress", MaxUploadsInProgress, 0, 1, 100, ErrTooManyUploads},
		{"a negative size", 0, 0, -1, 100, ErrNoRoom},
		{"no free room", 0, 0, 1, 0, ErrNoRoom},
	}
	for _, c := range cases {
		if got := MayReserve(c.inProgress, c.linkOwed, c.want, c.free); !errors.Is(got, c.err) || (c.err == nil && got != nil) {
			t.Errorf("%s: MayReserve = %v, want %v", c.name, got, c.err)
		}
	}
}

func TestUploadKept(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	fresh := reserve.Upload{LastWrite: now.Add(-time.Minute), Size: 10}
	idleEmpty := reserve.Upload{LastWrite: now.Add(-reserve.ActiveFor - time.Second), Size: 10}
	idleSome := reserve.Upload{LastWrite: now.Add(-23 * time.Hour), Received: 1, Size: 10}
	cases := []struct {
		name   string
		exists bool
		state  State
		u      reserve.Upload
		want   bool
	}{
		{"active link, fresh upload", true, Active, fresh, true},
		{"active link, idle without a byte", true, Active, idleEmpty, false},
		{"active link, idle with bytes", true, Active, idleSome, true},
		{"link deleted", false, Active, fresh, false},
		{"link disabled", true, Disabled, fresh, false},
		{"link expired", true, Expired, fresh, false},
		{"link broken", true, Broken, fresh, false},
		{"folder deleted", true, Deleted, fresh, false},
		{"folder in the trash", true, Trashed, idleSome, true},
		{"limit of files reached", true, Exhausted, idleSome, true},
	}
	for _, c := range cases {
		if got := UploadKept(c.exists, c.state, c.u, now); got != c.want {
			t.Errorf("%s: UploadKept = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestFinishedAnswered(t *testing.T) {
	for _, st := range []State{Active, Exhausted} {
		if !FinishedAnswered(st) {
			t.Errorf("%s: a finished upload is not answered", st)
		}
	}
	for _, st := range []State{Disabled, Broken, Deleted, Trashed, Expired} {
		if FinishedAnswered(st) {
			t.Errorf("%s: a finished upload is answered", st)
		}
	}
}
