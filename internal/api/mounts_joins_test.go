package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/space"
)

// indexMounted records the birth time Write or Stat returned.
func TestIndexMountedKeepsBirthTime(t *testing.T) {
	m := newMountEnv(t)
	m.write("photos/keep.txt", "k")
	id := m.mount("photos")
	e := space.Entry{Name: "a.txt", Size: 1, ModTime: time.Unix(10, 0), ChangeTime: time.Unix(11, 0),
		ID: space.FileID{Dev: 1, Ino: 2}, BirthNS: 12_000_000_000}
	n, err := indexMounted(t.Context(), store.New(m.db), newNode{SpaceID: id, Name: "a.txt", Size: 1, Now: time.Now()}, "a.txt", e)
	if err != nil {
		t.Fatal(err)
	}
	if !n.FsBtimeNs.Valid || n.FsBtimeNs.Int64 != e.BirthNS {
		t.Errorf("fs_btime_ns = %v, want %d", n.FsBtimeNs, e.BirthNS)
	}
}

// The administration answer carries the live offline subfolders and the
// suspect_empty cause.
func TestApplyStatusOfflineAndReplaced(t *testing.T) {
	var s Server
	j := s.applyStatus(mountScanJSON{}, space.Status{Progress: space.Progress{
		State: space.StateSuspectEmpty, Error: "replaced", Offline: []string{"usb", "nas/old"},
	}})
	b, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"offline":["usb","nas/old"]`) || !strings.Contains(string(b), `"error":"replaced"`) {
		t.Errorf("scan = %s", b)
	}
}

// busyMounts skips every folder scan, as the manager does while a full
// scan runs.
type busyMounts struct{ *fakeMounts }

func (busyMounts) RescanDir(context.Context, int64, string) error { return space.ErrScanBusy }

// A listing whose folder scan was skipped does not record the folder's
// times: the next listing still sees it changed.
func TestListingSkippedScanKeepsFolderChanged(t *testing.T) {
	m := newMountEnv(t)
	m.write("music/a.txt", "a")
	id := m.mount("music")
	m.srv.mounts = busyMounts{m.fm}
	wantStatus(t, m.do(http.MethodGet, spacePath(id), nil, withCookie(m.adminC)), http.StatusOK)
	row, err := store.New(m.db).GetMount(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if row.RootMtimeNs.Valid || row.RootCtimeNs.Valid {
		t.Errorf("root times recorded without a scan: %v %v", row.RootMtimeNs, row.RootCtimeNs)
	}
}

// unsafeSpace is a fake mounted space whose file system cannot rename
// without replacing.
type unsafeSpace struct{ *fakeSpace }

func (unsafeSpace) Rename(context.Context, space.Ref, string) (space.Ref, error) {
	return space.Ref{}, fmt.Errorf("rename: %w", space.ErrNoSafeRename)
}

// A file system without a safe rename answers 409 mount_unsafe_fs; a
// refused root (unverified among them) answers as an offline space.
func TestMountUnsafeFSAndRefusedRoot(t *testing.T) {
	m := newMountEnv(t)
	m.write("photos/a.txt", "a")
	id := m.mount("photos")
	file := m.index(id, "", "a.txt", false)
	m.fm.mu.Lock()
	us := unsafeSpace{m.fm.spaces[id]}
	m.fm.mu.Unlock()
	m.srv.openMount = func(int64) (space.Space, error) { return us, nil }
	wantError(t, m.do(http.MethodPatch, "/api/v1/nodes/"+file, map[string]any{"name": "b.txt"}, withCookie(m.adminC)),
		http.StatusConflict, "mount_unsafe_fs")
	if !m.onDisk("photos/a.txt") {
		t.Error("the file moved")
	}
	for _, r := range []space.RootReason{space.RootUnverified, space.RootIsData} {
		err := fmt.Errorf("open: %w", &space.RootError{Path: "/x", Reason: r})
		if got := mountError(err); got != errSpaceOffline {
			t.Errorf("mountError(%s) = %v, want space_offline", r, got)
		}
	}
}
