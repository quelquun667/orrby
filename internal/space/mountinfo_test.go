package space

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A Docker host: the data directory is the volume /srv/orrby:/data, and
// mounts were given under /mnt.
const dockerMountInfo = `21 1 0:20 / / rw,relatime - overlay overlay rw
36 21 8:1 /srv/orrby /data rw,relatime - ext4 /dev/sda1 rw
37 21 8:1 /srv/orrby/files /mnt/x rw,relatime - ext4 /dev/sda1 rw
38 21 8:17 / /mnt/disk rw,relatime - ext4 /dev/sdb1 rw
39 21 8:1 /srv /mnt/srv rw,relatime - ext4 /dev/sda1 rw
40 21 8:1 /home/my\040docs /mnt/docs rw,relatime - ext4 /dev/sda1 rw
41 21 8:1 /srv/orrby /mnt/same rw,relatime - ext4 /dev/sda1 rw
42 21 8:1 /srv/gone//deleted /mnt/gone rw,relatime - ext4 /dev/sda1 rw
43 21 8:1 /srv/orrby2 /mnt/near rw,relatime - ext4 /dev/sda1 rw
garbage line
`

func TestMountRelation(t *testing.T) {
	m := parseMountInfo(dockerMountInfo)
	if len(m) != 9 {
		t.Fatalf("parsed %d entries", len(m))
	}
	for _, tc := range []struct {
		root, data string
		want       RootReason
		sure       bool
	}{
		{"/mnt/x", "/data", RootInsideData, true},     // a bind of data/files
		{"/mnt/x/ab", "/data", RootInsideData, true},  // below such a bind
		{"/mnt/srv", "/data", RootContainsData, true}, // a bind of a parent
		{"/mnt/same", "/data", RootIsData, true},      // a bind of the directory itself
		{"/mnt/x", "/data/files", RootIsData, true},   // the data dir given deeper
		{"/mnt/disk/photos", "/data", "", true},       // another disk
		{"/mnt/docs", "/data", "", true},              // same disk, apart ("\040")
		{"/mnt/near", "/data", "", true},              // /srv/orrby2 is not below /srv/orrby
		{"/mnt/gone/a", "/data", "", false},           // a deleted folder: no answer
		{"/mnt/x", "relative", "", false},             // a path no mount holds
		{"/opt/app", "/data", "", true},               // the container's own file system
	} {
		got, sure := mountRelation(m, tc.root, tc.data)
		if got != tc.want || sure != tc.sure {
			t.Errorf("%s vs %s: %q %v, want %q %v", tc.root, tc.data, got, sure, tc.want, tc.sure)
		}
	}
	if _, sure := mountRelation(nil, "/mnt/x", "/data"); sure {
		t.Error("no table, yet sure")
	}
	if _, p, _ := fsPath(m, "/mnt/docs/a b"); p != "/home/my docs/a b" {
		t.Errorf("fsPath = %q", p)
	}
}

// Where the table lies: one NFS export mounted twice without sharing its
// superblock gets two device numbers, and looks like two file systems.
func TestMountRelationLiesOnTwoDevices(t *testing.T) {
	m := parseMountInfo("50 21 0:50 /export /data rw - nfs srv:/export rw\n51 21 0:51 /export/files /mnt/x rw - nfs srv:/export rw\n")
	if why, sure := mountRelation(m, "/mnt/x", "/data"); why != "" || !sure {
		t.Errorf("got %q %v: the lie is gone, update this test", why, sure)
	}
}

// The walk of the data directory is cut (dataWalkLimit): accepted only when
// the mount table answers for sure (#3 of the integrity review: the root
// was accepted past the limit).
func TestResolveRootWalkCut(t *testing.T) {
	dir := t.TempDir()
	mounts, data := filepath.Join(dir, "mnt"), filepath.Join(dir, "data")
	root := filepath.Join(mounts, "x")
	for _, p := range []string{root, filepath.Join(data, "a"), filepath.Join(data, "b"), filepath.Join(data, "c")} {
		must(t, os.MkdirAll(p, 0o750))
	}
	none := func() []mountEntry { return nil }
	apart := func() []mountEntry {
		return []mountEntry{{Dev: "1:1", Root: "/", Point: "/"}}
	}
	bound := func() []mountEntry { // root is a bind of data/c
		return []mountEntry{{Dev: "1:1", Root: "/", Point: "/"}, {Dev: "1:1", Root: filepath.Join(data, "c"), Point: root}}
	}
	reason := func(err error) RootReason {
		var re *RootError
		if errors.As(err, &re) {
			return re.Reason
		}
		if err != nil {
			return "other"
		}
		return ""
	}
	for _, tc := range []struct {
		name   string
		mounts func() []mountEntry
		limit  int
		want   RootReason
	}{
		{"cut, no table", none, 2, RootUnverified},
		{"cut, table sure", apart, 2, ""},
		{"whole walk, no table", none, 100, ""},
		{"bind seen in the table", bound, 100, RootInsideData},
		{"bind seen in the table, walk cut", bound, 1, RootInsideData},
	} {
		_, err := resolveRootWith(root, mounts, data, idOfPath, tc.mounts, tc.limit)
		if got := reason(err); got != tc.want {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
	// This machine's own table reads.
	if len(readMountTable()) == 0 {
		t.Error("no mount table on Linux")
	}
}
