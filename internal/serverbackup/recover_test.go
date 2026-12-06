package serverbackup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var errCut = errors.New("cut")

// stage makes a data folder with an old database and key, and a ready
// staging folder holding new ones.
func stage(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"orrby.db": "old db", "orrby.db-wal": "old wal", "orrby.db-shm": "old shm", "secret.key": "old key",
		filepath.Join(StagingDir, "orrby.db"):   "new db",
		filepath.Join(StagingDir, "secret.key"): "new key",
		filepath.Join(StagingDir, readyFile):    "ready",
	}
	if err := os.Mkdir(filepath.Join(dir, StagingDir), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func read(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // G304: a test file
	if err != nil {
		return "<none>"
	}
	return string(b)
}

// checkRestored fails unless dir holds the new database and key, and the
// old files are all in one before-restore folder, with the mark of the
// pause the restored server owes.
func checkRestored(t *testing.T, dir string) {
	t.Helper()
	if db, key := read(dir, "orrby.db"), read(dir, "secret.key"); db != "new db" || key != "new key" {
		t.Fatalf("database %q with key %q", db, key)
	}
	if pending, err := PausePending(dir); err != nil || !pending {
		t.Errorf("the pause of the off-site copy is not marked: %v, %v", pending, err)
	}
	for _, gone := range []string{"orrby.db-wal", "orrby.db-shm", StagingDir} {
		if _, err := os.Lstat(filepath.Join(dir, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left", gone)
		}
	}
	asides, _ := filepath.Glob(filepath.Join(dir, "backups", "before-restore-*"))
	if len(asides) != 1 {
		t.Fatalf("before-restore folders: %v", asides)
	}
	for name, want := range map[string]string{"orrby.db": "old db", "orrby.db-wal": "old wal", "orrby.db-shm": "old shm", "secret.key": "old key"} {
		if got := read(asides[0], name); got != want {
			t.Errorf("aside %s: %q", name, got)
		}
	}
}

// Recover stopped after each of its steps, then run again, ends with the
// restored server whole; before the aside record, a stop leaves the old one
// whole. The database of one never meets the key of the other.
func TestRecoverStoppedAtEachStep(t *testing.T) {
	var steps []string
	recoverStep = func(s string) error { steps = append(steps, s); return nil }
	t.Cleanup(func() { recoverStep = nil })
	if restored, err := Recover(stage(t), nil); err != nil || !restored {
		t.Fatal(restored, err)
	}
	if len(steps) != 9 {
		t.Fatalf("steps: %v", steps)
	}
	for i, at := range steps {
		t.Run(at, func(t *testing.T) {
			dir := stage(t)
			n := 0
			recoverStep = func(string) error {
				n++
				if n == i+1 {
					return errCut
				}
				return nil
			}
			if _, err := Recover(dir, nil); !errors.Is(err, errCut) {
				t.Fatalf("not cut: %v", err)
			}
			// The pair in the data folder is never mixed: the old one, or
			// nothing yet, or the new database with the old key aside.
			db, key := read(dir, "orrby.db"), read(dir, "secret.key")
			if (db == "old db" && key == "new key") || (db == "new db" && key == "old key") {
				t.Fatalf("mixed: %q with %q", db, key)
			}
			recoverStep = nil
			restored, err := Recover(dir, nil)
			if err != nil || !restored {
				t.Fatalf("again: %v, %v", restored, err)
			}
			checkRestored(t, dir)
		})
	}
}

// A staging folder that is not ready is removed, and the server stays as
// it was.
func TestRecoverRemovesAnUnfinishedRestore(t *testing.T) {
	dir := stage(t)
	if err := os.Remove(filepath.Join(dir, StagingDir, readyFile)); err != nil {
		t.Fatal(err)
	}
	restored, err := Recover(dir, nil)
	if err != nil || restored {
		t.Fatal(restored, err)
	}
	if read(dir, "orrby.db") != "old db" || read(dir, "secret.key") != "old key" {
		t.Error("the server changed")
	}
	noStaging(t, dir)
	if restored, err := Recover(t.TempDir(), nil); err != nil || restored {
		t.Errorf("nothing to do: %v, %v", restored, err)
	}
}

// The mark of the pause outlives the staging folder: once the restore is
// in place, Recover reports nothing more, and the mark stays until the
// pause clears it. A server that restored nothing has none.
func TestRecoverMarksThePausePending(t *testing.T) {
	dir := stage(t)
	if restored, err := Recover(dir, nil); err != nil || !restored {
		t.Fatal(restored, err)
	}
	for range 2 {
		if restored, err := Recover(dir, nil); err != nil || restored {
			t.Fatalf("again: %v, %v", restored, err)
		}
		if pending, err := PausePending(dir); err != nil || !pending {
			t.Fatalf("the mark went with the staging folder: %v, %v", pending, err)
		}
	}
	// The mark holds an id, the same at every start, another for another restore.
	id, pending, err := PausePendingID(dir)
	if err != nil || !pending || len(id) != 32 {
		t.Fatalf("PausePendingID() = %q, %v, %v", id, pending, err)
	}
	if again, _, _ := PausePendingID(dir); again != id {
		t.Errorf("id %q then %q", id, again)
	}
	if err := ClearPausePending(dir); err != nil {
		t.Fatal(err)
	}
	if pending, err := PausePending(dir); err != nil || pending {
		t.Errorf("after clearing: %v, %v", pending, err)
	}
	if id, pending, err := PausePendingID(dir); err != nil || pending || id != "" {
		t.Errorf("PausePendingID() with no mark = %q, %v, %v", id, pending, err)
	}
	other := stage(t)
	if _, err := Recover(other, nil); err != nil {
		t.Fatal(err)
	}
	if again, _, _ := PausePendingID(other); again == id {
		t.Errorf("two restores, the same id %q", id)
	}
	if err := ClearPausePending(dir); err != nil {
		t.Errorf("clearing twice: %v", err)
	}
	fresh := t.TempDir()
	if _, err := Recover(fresh, nil); err != nil {
		t.Fatal(err)
	}
	if pending, err := PausePending(fresh); err != nil || pending {
		t.Errorf("no restore, yet a mark: %v, %v", pending, err)
	}
}

// A mark left by an earlier restore that could not remove it is replaced
// by the next restore into the same folder: its old id may already be
// recorded as seen in the restored database, and the copy would go on
// without its pause (issue #66). A file left half-written aside by a stop
// does not block the mark either.
func TestRecoverReplacesAMarkLeftByAnEarlierRestore(t *testing.T) {
	dir := stage(t)
	if _, err := Recover(dir, nil); err != nil {
		t.Fatal(err)
	}
	first, pending, err := PausePendingID(dir)
	if err != nil || !pending || len(first) != 32 {
		t.Fatalf("PausePendingID() = %q, %v, %v", first, pending, err)
	}
	// The same folder restored again, the first mark still there.
	if err := os.Mkdir(filepath.Join(dir, StagingDir), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"orrby.db": "newer db", "secret.key": "newer key", readyFile: "ready"} {
		if err := os.WriteFile(filepath.Join(dir, StagingDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, PausePendingFile+".new"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if restored, err := Recover(dir, nil); err != nil || !restored {
		t.Fatal(restored, err)
	}
	if got := read(dir, "orrby.db"); got != "newer db" {
		t.Fatalf("database %q after the second restore", got)
	}
	second, pending, err := PausePendingID(dir)
	if err != nil || !pending || len(second) != 32 {
		t.Fatalf("PausePendingID() after the second restore = %q, %v, %v", second, pending, err)
	}
	if second == first {
		t.Errorf("the second restore kept the mark of the first, id %q: its pause would be skipped", first)
	}
	if _, err := os.Lstat(filepath.Join(dir, PausePendingFile+".new")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the file aside is still there: %v", err)
	}
}

// Two restores in the same second keep both sets of old files.
func TestRecoverNeverOverwritesAnAsideFolder(t *testing.T) {
	now = func() time.Time { return time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = time.Now })
	dir := stage(t)
	taken := filepath.Join(dir, "backups", "before-restore-20261205T030000Z")
	if err := os.MkdirAll(taken, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taken, "orrby.db"), []byte("older"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Recover(dir, nil); err != nil {
		t.Fatal(err)
	}
	if read(taken, "orrby.db") != "older" || read(taken+"-2", "orrby.db") != "old db" {
		t.Error("an aside folder was overwritten")
	}
}
