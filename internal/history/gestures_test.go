package history

// Gestures played through the real triggers on space 5 (followed, floor
// 1000, sam reads its root), dates stamped by hand after each gesture.

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

const (
	rD = "00000000-0000-4000-8000-000000000101"
	rF = "00000000-0000-4000-8000-000000000102"
	rE = "00000000-0000-4000-8000-000000000103"
	rM = "00000000-0000-4000-8000-000000000104"
)

// stamp dates the lines and blobs the triggers just wrote (unixepoch()).
func (f *fixture) stamp(t int64) {
	f.t.Helper()
	f.exec(fmt.Sprintf(`UPDATE node_history SET at = %d WHERE at > 100000`, t),
		fmt.Sprintf(`UPDATE history_blobs SET released_at = %d WHERE released_at > 100000`, t))
}

func (f *fixture) gesture(t int64, stmts ...string) {
	f.t.Helper()
	f.exec(stmts...)
	f.stamp(t)
}

func revNode(id, parent, name string, dir bool, key string, size, t int64) string {
	p, k := "NULL", "NULL"
	if parent != "" {
		p = "'" + parent + "'"
	}
	if key != "" {
		k = "'" + key + "'"
	}
	return fmt.Sprintf(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key, created_at, updated_at)
		VALUES ('%s', 5, %s, '%s', %v, %d, '%s', %s, %d, %d)`, id, p, name, dir, size, mimeOf(dir), k, t, t)
}

func upd(id, set string) string { return `UPDATE nodes SET ` + set + ` WHERE id = '` + id + `'` }

func revGestures(f *fixture) {
	f.gesture(1100,
		revNode(rD, "", "D", true, "", 0, 1100),
		revNode(rF, rD, "f.txt", false, "ka", 10, 1100),
		revNode(rE, rD, "e.txt", false, "ke", 5, 1100),
		revNode(rM, "", "m.txt", false, "km", 1, 1100))
	f.gesture(1200, upd(rF, `object_key = 'kb', size = 20, updated_at = 1200`))
	f.gesture(1300, upd(rF, `object_key = 'kc', size = 30, updated_at = 1300`))
	f.gesture(1400, upd(rF, `name = 'g.txt'`))
	f.gesture(1500, upd(rM, `parent_id = '`+rD+`'`))
	f.gesture(1600, upd(rM, `parent_id = NULL`))
	f.gesture(1700, upd(rF, `deleted_at = 1700, trash_batch = 'b9'`))
	f.gesture(1800, upd(rF, `deleted_at = NULL, trash_batch = NULL`))
	f.gesture(1900, `DELETE FROM nodes WHERE id = '`+rE+`'`)
	// One UPDATE, two lines (content and move) at one instant.
	f.gesture(2000, upd(rF, `name = 'h.txt', object_key = 'kd', size = 40, updated_at = 2000`))
	// Two statements in one second.
	f.gesture(2100, upd(rF, `name = 'i.txt'`), upd(rF, `name = 'j.txt'`))
}

func listing(items []addon.HistoryItem) string {
	var out []string
	for _, it := range items {
		out = append(out, fmt.Sprintf("%s/%d/%d/%d", it.Name, it.Size, it.Modified.Unix(), it.Created.Unix()))
	}
	return strings.Join(out, ",")
}

func TestChildrenFollowsGestures(t *testing.T) {
	f := newFixture(t)
	revGestures(f)
	for _, tt := range []struct {
		at   int64
		want string
	}{
		{1099, ""},
		{1100, "e.txt/5/1100/1100,f.txt/10/1100/1100"},
		{1199, "e.txt/5/1100/1100,f.txt/10/1100/1100"},
		{1200, "e.txt/5/1100/1100,f.txt/20/1200/1100"},
		{1300, "e.txt/5/1100/1100,f.txt/30/1300/1100"},
		{1400, "e.txt/5/1100/1100,g.txt/30/1300/1100"},
		{1500, "e.txt/5/1100/1100,g.txt/30/1300/1100,m.txt/1/1100/1100"},
		{1600, "e.txt/5/1100/1100,g.txt/30/1300/1100"},
		{1700, "e.txt/5/1100/1100"},
		{1800, "e.txt/5/1100/1100,g.txt/30/1300/1100"},
		{1900, "g.txt/30/1300/1100"},
		{2000, "h.txt/40/2000/1100"},
		{2100, "j.txt/40/2000/1100"},
		{4999, "j.txt/40/2000/1100"},
	} {
		got, err := f.r.Children(t.Context(), samID, 5, rD, at(tt.at))
		if err != nil {
			t.Fatalf("%d: %v", tt.at, err)
		}
		if s := listing(got.Items); s != tt.want {
			t.Errorf("at %d: %q, want %q", tt.at, s, tt.want)
		}
	}
	root, err := f.r.Children(t.Context(), samID, 5, "", at(1500))
	if err != nil || names(root.Items) != "D:same" {
		t.Errorf("root at 1500: %v %s", err, names(root.Items))
	}
	if _, err := f.r.Children(t.Context(), samID, 5, rD, at(999)); !errors.As(err, new(*addon.BeforeFloorError)) {
		t.Errorf("before floor: %v", err)
	}
}

func TestVersionsFollowGestures(t *testing.T) {
	f := newFixture(t)
	revGestures(f)
	vl, err := f.r.Versions(t.Context(), samID, rF)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, v := range vl.Versions {
		out = append(out, fmt.Sprintf("%d-%d/%d/%v/%v", v.At.Unix(), v.Until.Unix(), v.Size, v.Current, v.Available))
	}
	want := "2000--62135596800/40/true/true,1300-2000/30/false/true,1200-1300/20/false/true,1100-1200/10/false/true"
	if s := strings.Join(out, ","); s != want {
		t.Errorf("versions: %s\nwant      %s", s, want)
	}
}

func TestActivityFollowsGestures(t *testing.T) {
	f := newFixture(t)
	revGestures(f)
	a, err := f.r.Activity(t.Context(), samID, 5, rD, time.Time{}, time.Time{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range a.Changes {
		out = append(out, fmt.Sprintf("%d:%d", p.At.Unix(), p.N))
	}
	want := "1100:2,1200:1,1300:1,1400:1,1500:1,1600:1,1700:1,1800:1,1900:1,2000:1,2100:1"
	if s := strings.Join(out, ","); s != want || a.More {
		t.Errorf("activity: %s more %v", s, a.More)
	}
	a, _ = f.r.Activity(t.Context(), samID, 5, rD, at(1500), at(1700), 2)
	if len(a.Changes) != 2 || a.Changes[0].At.Unix() != 1500 || !a.More {
		t.Errorf("bounded: %+v", a)
	}
	a, _ = f.r.Activity(t.Context(), samID, 5, rD, at(1700), at(1700), 1)
	if len(a.Changes) != 1 || a.More {
		t.Errorf("exact limit: %+v", a)
	}
}

func TestActivityRootFollowsGestures(t *testing.T) {
	f := newFixture(t)
	revGestures(f)
	a, err := f.r.Activity(t.Context(), samID, 5, "", time.Time{}, time.Time{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range a.Changes {
		out = append(out, fmt.Sprintf("%d:%d", p.At.Unix(), p.N))
	}
	if s := strings.Join(out, ","); s != "1100:2,1500:1,1600:1" {
		t.Errorf("root activity: %s", s)
	}
}

// Nothing before the floor, even while lines are left there.
func TestActivityStartsAtFloor(t *testing.T) {
	f := newFixture(t)
	f.gesture(1100, revNode(rE, "", "e.txt", false, "ke", 5, 1100))
	f.gesture(1200, upd(rE, `name = 'e2.txt'`))
	f.exec(`UPDATE history_spaces SET floor_at = 1500 WHERE space_id = 5`)
	a, err := f.r.Activity(t.Context(), samID, 5, "", time.Time{}, time.Time{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range a.Changes {
		if p.At.Unix() < 1500 {
			t.Errorf("point %d before the floor", p.At.Unix())
		}
	}
}
