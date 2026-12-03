package space

import (
	"os"
	"path"
	"strconv"
	"strings"
)

// mountEntry is one line of /proc/self/mountinfo (proc(5)).
type mountEntry struct {
	Dev   string // "major:minor" of the file system
	Root  string // the folder of that file system shown here: "/" unless a bind mount
	Point string // where it is mounted
}

// readMountTable reads this process's mount table; nil when there is none
// (not Linux, /proc not mounted).
func readMountTable() []mountEntry {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	return parseMountInfo(string(b))
}

// parseMountInfo reads the fields it needs from the lines of mountinfo:
// "36 35 98:0 /mnt1 /mnt2 rw,noatime master:1 - ext3 /dev/root rw".
func parseMountInfo(s string) []mountEntry {
	var out []mountEntry
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || !strings.HasPrefix(f[3], "/") || !strings.HasPrefix(f[4], "/") {
			continue
		}
		out = append(out, mountEntry{Dev: f[2], Root: unescapeMount(f[3]), Point: unescapeMount(f[4])})
	}
	return out
}

// unescapeMount undoes the octal escapes of mountinfo (\040 for a space,
// \011, \012, \134).
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// fsPath returns the device of the file system holding abs and the path of
// abs inside it: the mount whose point holds abs most closely; of two at the
// same point, the last listed (it hides the other). false when no mount
// holds it or its folder was deleted.
func fsPath(entries []mountEntry, abs string) (dev, p string, ok bool) {
	best := -1
	for i, e := range entries {
		if Contains(e.Point, abs) && (best < 0 || len(e.Point) >= len(entries[best].Point)) {
			best = i
		}
	}
	if best < 0 || strings.HasSuffix(entries[best].Root, `//deleted`) {
		return "", "", false
	}
	e := entries[best]
	rest := abs
	if e.Point != "/" {
		rest = strings.TrimPrefix(abs, e.Point)
	}
	return e.Dev, path.Join(e.Root, rest), true
}

// mountRelation tells from the mount table whether the root and the data
// directory (both resolved) are one folder, or one holds the other, inside
// the same file system, whatever the paths they are mounted at. sure is
// false when the table cannot say (empty, a path no mount holds).
//
// Where it lies: two mounts of one file system with two device numbers
// (two NFS mounts of one export that do not share their superblock, some
// FUSE file systems) look like two file systems, so a bind made that way is
// "apart" for sure. The identity checks and the scanner's SkipDataDir are
// then all that is left.
func mountRelation(entries []mountEntry, root, data string) (RootReason, bool) {
	if len(entries) == 0 {
		return "", false
	}
	rd, rp, ok1 := fsPath(entries, root)
	dd, dp, ok2 := fsPath(entries, data)
	switch {
	case !ok1 || !ok2:
		return "", false
	case rd != dd:
		return "", true
	case rp == dp:
		return RootIsData, true
	case Contains(rp, dp):
		return RootContainsData, true
	case Contains(dp, rp):
		return RootInsideData, true
	}
	return "", true
}
