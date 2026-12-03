package history

import (
	"testing"
	"time"
)

// After a pause, the restart writes the "gone" lines at the new floor. The
// listing at the floor is where the timeline starts: Activity reports no
// change at the floor, so every point it gives can be rebuilt one second
// before (as ActivityPoint promises).
func TestActivityPointsRebuildAfterRestart(t *testing.T) {
	f := newFixture(t)
	f.gesture(1100, revNode(rE, "", "e.txt", false, "ke", 5, 1100))
	f.exec(`UPDATE history_spaces SET recording = 0 WHERE space_id = 5`,
		`DELETE FROM nodes WHERE id = '`+rE+`'`,
		`UPDATE history_spaces SET recording = 1, floor_at = 1500 WHERE space_id = 5`)
	a, err := f.r.Activity(t.Context(), samID, 5, "", time.Time{}, time.Time{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range a.Changes {
		if _, err := f.r.Children(t.Context(), samID, 5, "", p.At.Add(-time.Second)); err != nil {
			t.Errorf("point %d: rebuilding one second before: %v", p.At.Unix(), err)
		}
	}
}
