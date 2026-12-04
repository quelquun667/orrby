package addonhost

import (
	"errors"
	"os"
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

// spoolFakeCore is a core with a spool and the disk check of roomFakeCore.
type spoolFakeCore struct {
	roomFakeCore
	dir    string
	opened int
}

func (c *spoolFakeCore) SpoolFile() (*os.File, error) {
	c.opened++
	return os.CreateTemp(c.dir, "put-*")
}

// spoolOnlyCore has a spool but no disk check.
type spoolOnlyCore struct {
	fakeCore
	opened int
}

func (c *spoolOnlyCore) SpoolFile() (*os.File, error) {
	c.opened++
	return nil, errors.New("opened without a disk check")
}

// Host.Spool is open to an addon without the loopback (the probe declares
// no capability), but only while the disk keeps the uploads' margin free:
// it asks the core's check for 0 more bytes, and on "no room" answers
// addon.ErrDiskFull without opening a file. A core without the check
// refuses, as RequireRoom does.
func TestHostSpoolRoom(t *testing.T) {
	core := &spoolFakeCore{dir: t.TempDir()}
	_, h := startedHost(t, testDB(t), core)
	f, err := h.Spool()
	if err != nil {
		t.Fatalf("spool for an addon without the loopback: %v", err)
	}
	_ = f.Close()
	if len(core.asked) != 1 || core.asked[0] != 0 {
		t.Errorf("the disk check was asked %v, want [0]", core.asked)
	}
	core.err = api.ErrNoRoom
	if f, err := h.Spool(); !errors.Is(err, addon.ErrDiskFull) || f != nil {
		t.Errorf("no room: %v %v, want addon.ErrDiskFull", f, err)
	}
	if core.opened != 1 {
		t.Errorf("%d spool files opened, want 1: one was opened without room", core.opened)
	}

	bare := &spoolOnlyCore{}
	_, h2 := startedHost(t, testDB(t), bare)
	if f, err := h2.Spool(); err == nil || f != nil || bare.opened != 0 {
		t.Errorf("a core without the disk check: %v %v, %d opened", f, err, bare.opened)
	}
}
