package history

import (
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
)

// After the purge compacts the lines before the floor, the version that
// spans the floor starts at the line kept (a rename): it is still dated by
// its content (modified_at). Its id may change: the old one then answers
// ErrNotFound, never another content.
func TestVersionDateAcrossCompactedFloor(t *testing.T) {
	f := newFixture(t)
	f.gesture(1100, revNode(rF, "", "f.txt", false, "ka", 10, 1100))
	f.gesture(1200, upd(rF, `object_key = 'kb', size = 20, updated_at = 1200`))
	f.gesture(1400, upd(rF, `name = 'g.txt'`))
	before, err := f.r.Versions(t.Context(), samID, rF)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE history_spaces SET floor_at = 1500 WHERE space_id = 5`)
	if _, err := store.New(f.db).HistoryCompact(t.Context(), store.HistoryCompactParams{SpaceID: 5, FromAt: 0, FloorAt: 1500, MaxRows: 1000}); err != nil {
		t.Fatal(err)
	}
	after, err := f.r.Versions(t.Context(), samID, rF)
	if err != nil {
		t.Fatal(err)
	}
	cur := after.Versions[0]
	if !cur.At.Equal(at(1200)) {
		t.Errorf("current version dated %d after compaction, got its content at 1200", cur.At.Unix())
	}
	if old := before.Versions[0].ID; old != cur.ID {
		if _, err := f.serve(samID, rF, old, true, "", nil); !errors.Is(err, addon.ErrNotFound) {
			t.Errorf("an id gone with the compaction: %v, want ErrNotFound", err)
		}
	}
}
