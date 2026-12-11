package api

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// Two "Replace" moves onto the same name at the same time. The
// transactions are serialised (BEGIN IMMEDIATE): the second one meets the
// item the first moved. With replaceId it is refused (409 conflict_changed),
// without it it trashes that item, which stays restorable. Nothing is lost.
func TestMoveConflictConcurrentReplace(t *testing.T) {
	t.Parallel()
	for _, withID := range []bool{true, false} {
		name := map[bool]string{true: "with replaceId", false: "without replaceId"}[withID]
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := &moveConflictTest{filesTest: newFilesTest(t), age: "new"}
			m.add("dest", m.alexSpace, "", "Dest", true, "")
			m.add("other", m.alexSpace, "", "Other", true, "")
			m.add("there", m.alexSpace, "dest", "a.txt", false, "there")
			m.add("mine", m.alexSpace, "", "a.txt", false, "mine!!")
			m.add("mine2", m.alexSpace, "other", "a.txt", false, "mine2!!")
			body := map[string]any{"parentId": "dest", "onConflict": "replace"}
			if withID {
				body["replaceId"] = "there"
			}
			var wg sync.WaitGroup
			start := make(chan struct{})
			recs := make([]*httptest.ResponseRecorder, 2)
			for i, id := range []string{"mine", "mine2"} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					recs[i] = m.move(id, body)
				}()
			}
			close(start)
			wg.Wait()
			ok, changed := 0, 0
			for _, r := range recs {
				switch r.Code {
				case http.StatusOK:
					ok++
				case http.StatusConflict:
					changed++
				default:
					t.Fatalf("status %d: %s", r.Code, r.Body)
				}
			}
			if withID && (ok != 1 || changed != 1) {
				t.Errorf("with replaceId: %d ok, %d conflict_changed; want 1 and 1", ok, changed)
			}
			if !withID && ok != 2 {
				t.Errorf("without replaceId: %d ok; want 2", ok)
			}
			// One live a.txt in Dest; everything else is live elsewhere or in the trash, in a batch.
			if n := m.count(`SELECT count(*) FROM nodes WHERE parent_id = 'dest' AND name = 'a.txt' AND deleted_at IS NULL`); n != 1 {
				t.Errorf("%d live a.txt in Dest, want 1", n)
			}
			if n := m.count(`SELECT count(*) FROM nodes WHERE id IN ('there','mine','mine2')`); n != 3 {
				t.Errorf("%d of the 3 nodes remain, want 3", n)
			}
			if n := m.count(`SELECT count(*) FROM nodes WHERE id IN ('there','mine','mine2') AND deleted_at IS NOT NULL AND trash_batch IS NULL`); n != 0 {
				t.Errorf("%d trashed without a batch", n)
			}
			wantTrashed := 1
			if !withID {
				wantTrashed = 2
			}
			if n := m.count(`SELECT count(*) FROM nodes WHERE id IN ('there','mine','mine2') AND deleted_at IS NOT NULL`); n != wantTrashed {
				t.Errorf("%d in the trash, want %d", n, wantTrashed)
			}
			if withID && m.deletedAt("there").Valid == false {
				t.Error("there is not in the trash")
			}
		})
	}
}
