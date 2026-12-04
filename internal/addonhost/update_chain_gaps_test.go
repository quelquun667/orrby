package addonhost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The core's copy of an earlier start is named by the row, then removed by
// hand: the next start takes a new copy, records it, and the error names it.
func TestLifeTheCoreCopyNamedByTheRowIsGoneTakesANewCopy(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "one", "two")
	bootAs(t, database, backups, "1.2.0", "", &fake{id: "one", migrations: upTo("one", 1, 0)}, &fake{id: "two", migrations: upTo("two", 1, 0)})
	core := filepath.Join(backups, "orrby-36-to-37-20261204T100000Z.db")
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(t.Context(), `VACUUM INTO ?`, core); err != nil {
		t.Fatal(err)
	}
	bootAs(t, database, backups, "1.3.0", core, failedUpdate()...)
	if row := readChain(t, database); row.Copy != filepath.Base(core) {
		t.Fatalf("setup: the row names %s, want the core's copy", row.Copy)
	}
	if err := os.Remove(core); err != nil {
		t.Fatal(err)
	}
	bootAs(t, database, backups, "1.3.0", "", failedUpdate()...)
	c := updateCopies(t, backups)
	if len(c) != 1 {
		t.Fatalf("copies %v: want one new copy, the core's being gone", c)
	}
	row := readChain(t, database)
	if row.Copy != filepath.Base(c[0]) {
		t.Fatalf("the row names %s, want the new copy %s", row.Copy, filepath.Base(c[0]))
	}
	if msg := lastError(t, database, "two").String; !strings.Contains(msg, c[0]) {
		t.Fatalf("the error does not name the new copy %s: %q", c[0], msg)
	}
	if _, err := os.Stat(core); err == nil {
		t.Fatal("the core's copy is back")
	}
}

// 1.3.0 started and counted its start, then stopped before the addons booted
// (the row is not taken up). It starts again: the first copy is taken up, not
// a second one, and the error names it, so it still takes back to 1.2.0.
func TestLifeAStartStoppedBeforeTheAddonsKeepsTheCopy(t *testing.T) {
	database, backups, c1 := lifeStart(t)
	recordBootOf(t, database, "1.3.0") // 1.3.0 starts; Boot does not run
	bootAs(t, database, backups, "1.3.0", "", failedUpdate()...)
	if c := updateCopies(t, backups); len(c) != 1 || c[0] != c1 {
		t.Fatalf("copies %v: want only the first one, %s", c, c1)
	}
	if row := readChain(t, database); row.Copy != filepath.Base(c1) || row.Version != "1.3.0" {
		t.Fatalf("the row %+v does not name the first copy %s", row, filepath.Base(c1))
	}
	if msg := lastError(t, database, "two").String; !strings.Contains(msg, c1) {
		t.Fatalf("the error does not name the first copy %s: %q", c1, msg)
	}
	c := openCopy(t, c1)
	if version(t, c, "one") != 1 || version(t, c, "two") != 1 {
		t.Fatalf("the first copy holds one %d, two %d: it no longer takes back to 1.2.0",
			version(t, c, "one"), version(t, c, "two"))
	}
}

// Another version started between (1.2.0, which knows the row): its start
// does not renew the row, so the next start of 1.3.0 sees a jump and takes a
// new copy of the database as 1.2.0 left it, as before.
func TestLifeAnotherVersionStoppedBeforeTheAddonsTakesANewCopy(t *testing.T) {
	database, backups, c1 := lifeStart(t)
	recordBootOf(t, database, "1.2.0") // 1.2.0 starts; Boot does not run
	bootAs(t, database, backups, "1.3.0", "", failedUpdate()...)
	c2 := newerCopy(t, updateCopies(t, backups), c1)
	if row := readChain(t, database); row.Copy != filepath.Base(c2) {
		t.Fatalf("the row names %s, want the new copy %s", row.Copy, filepath.Base(c2))
	}
	if msg := lastError(t, database, "two").String; !strings.Contains(msg, c2) {
		t.Fatalf("the error does not name the new copy %s: %q", c2, msg)
	}
}
