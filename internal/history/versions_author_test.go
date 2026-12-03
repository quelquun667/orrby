package history

import "testing"

// A content brought back (the old object named again, as a restore does)
// keeps, on its first version, the author of that version: each version
// takes the last event of its object up to its own date.
func TestVersionAuthorOfRestoredContent(t *testing.T) {
	f := newFixture(t)
	f.gesture(1100, revNode(rF, "", "f.txt", false, "ka", 10, 1100))
	f.gesture(1200, upd(rF, `object_key = 'kb', size = 20`))
	f.gesture(1300, upd(rF, `object_key = 'ka', size = 10`))
	f.exec(`INSERT INTO node_events (node_id, space_id, type, object_key, size, at, user_id) VALUES
		('` + rF + `', 5, 'update', 'ka', 10, 1100, 1), ('` + rF + `', 5, 'update', 'kb', 20, 1200, 2),
		('` + rF + `', 5, 'update', 'ka', 10, 1300, 2)`)
	vl, err := f.r.Versions(t.Context(), admID, rF)
	if err != nil || len(vl.Versions) != 3 {
		t.Fatalf("%v %+v", err, vl)
	}
	for i, want := range []struct {
		by   int64
		name string
	}{{2, "sam"}, {2, "sam"}, {1, "alex"}} {
		if v := vl.Versions[i]; int64(v.By) != want.by || v.ByName != want.name {
			t.Errorf("version at %d attributed to %d %q, want %d %q", v.At.Unix(), v.By, v.ByName, want.by, want.name)
		}
	}
}
