package history

import (
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
)

// #329: a restore never makes a file appear under a name a file type rule
// of its space refuses now (renamed back, or out of the trash), as an
// upload, a copy or a rename of it would be refused: the file stays as it
// is and is listed (file_type_blocked). A file already there under a
// refused name may still get its old content back, and the other items of
// the restore go through.
func TestRestoreLeavesOutABlockedFileType(t *testing.T) {
	f := newFixture(t)
	writable(f)
	f.gesture(1100,
		revNode(zD, "", "D", true, "", 0, 1100),
		revNode(zA, zD, "a.txt", false, "ka", 1, 1100),
		revNode(zB, zD, "b.exe", false, "kb", 1, 1100),
		revNode(zC, zD, "c.exe", false, "kc", 1, 1100),
		revNode(zE, zD, "e.exe", false, "ke", 1, 1100))
	f.gesture(1200, upd(zA, `name = 'a.md'`), upd(zB, `name = 'b.txt'`),
		upd(zC, `deleted_at = 1200, trash_batch = 'tb'`), upd(zE, `object_key = 'ke2', updated_at = 1200`))
	f.exec(`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', 'exe', 'deny', 1)`)
	plan, _, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if got := counts(plan); got != "r0 c1 m1 t0 b0 [b.exe:file_type_blocked,c.exe:file_type_blocked]" {
		t.Errorf("plan %s", got)
	}
	err = f.r.readTx(t.Context(), func(q *store.Queries) error {
		for id, want := range map[string]string{zA: "a.txt", zB: "b.txt", zC: "c.exe", zE: "e.exe"} {
			n, err := q.GetNode(t.Context(), id)
			if err != nil {
				return err
			}
			if n.Name != want {
				t.Errorf("%s named %q, want %q", id, n.Name, want)
			}
			if trashed := n.DeletedAt.Valid; trashed != (id == zC) {
				t.Errorf("%s trashed %v", want, trashed)
			}
			if id == zE && n.ObjectKey.String != "ke" {
				t.Errorf("e.exe holds %q, want its old content ke", n.ObjectKey.String)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// #329: restoreTypeRefused, the decision alone. Pure.
func TestRestoreTypeRefused(t *testing.T) {
	allowed := func(name string) bool { return name != "x.exe" && name != "y.exe" }
	live := func(name string) *store.Node { return &store.Node{Name: name} }
	trashed := &store.Node{Name: "x.exe"}
	trashed.DeletedAt.Valid = true
	for _, c := range []struct {
		name string
		op   restoreOp
		want bool
	}{
		{"created again", restoreOp{name: "x.exe", place: true}, true},
		{"out of the trash", restoreOp{name: "x.exe", place: true, now: trashed}, true},
		{"renamed back", restoreOp{name: "x.exe", place: true, now: live("x.txt")}, true},
		{"refused already, moved", restoreOp{name: "x.exe", place: true, now: live("y.exe")}, false},
		{"content only", restoreOp{name: "x.exe", content: true, now: live("x.exe")}, false},
		{"allowed name", restoreOp{name: "x.txt", place: true}, false},
		{"a folder", restoreOp{name: "x.exe", place: true, line: store.NodeHistory{IsDir: true}}, false},
	} {
		if got := restoreTypeRefused(&c.op, allowed); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
