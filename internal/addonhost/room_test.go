package addonhost

import (
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

// roomCore is a core whose disk check answers what the test says.
type roomFakeCore struct {
	fakeCore
	err   error
	asked []int64
}

func (c *roomFakeCore) DiskRoom(size int64) error {
	c.asked = append(c.asked, size)
	return c.err
}

// Host.RequireRoom hands the size to the core and turns its "no room" into
// the contract's addon.ErrDiskFull; any other failure is returned as it is,
// and a core without the check refuses (it never lets a write through).
func TestHostRequireRoom(t *testing.T) {
	database := testDB(t)
	core := &roomFakeCore{}
	_, h := startedHost(t, database, core)
	ctx := t.Context()
	if err := h.RequireRoom(ctx, 4096); err != nil {
		t.Errorf("room: %v", err)
	}
	if len(core.asked) != 1 || core.asked[0] != 4096 {
		t.Errorf("the core was asked %v, want [4096]", core.asked)
	}
	core.err = api.ErrNoRoom
	if err := h.RequireRoom(ctx, 1); !errors.Is(err, addon.ErrDiskFull) {
		t.Errorf("no room: %v, want addon.ErrDiskFull", err)
	}
	broken := errors.New("statfs failed")
	core.err = broken
	if err := h.RequireRoom(ctx, 1); !errors.Is(err, broken) || errors.Is(err, addon.ErrDiskFull) {
		t.Errorf("a failed check: %v, want it returned as it is", err)
	}

	_, bare := startedHost(t, testDB(t), fakeCore{})
	if err := bare.RequireRoom(ctx, 1); err == nil {
		t.Error("a core without the disk check let a write through")
	}
}
