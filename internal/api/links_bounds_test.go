package api

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stuckTarget is a LinkTarget that ignores its context: it returns only
// once released.
type stuckTarget struct {
	release chan struct{}
	calls   atomic.Int32
	running atomic.Int32
}

func (t *stuckTarget) LinkedObjects(context.Context, int64, []string) (map[string]LinkedObject, error) {
	t.calls.Add(1)
	t.running.Add(1)
	defer t.running.Add(-1)
	<-t.release
	return map[string]LinkedObject{}, nil
}

// An addon that ignores its context keeps at most linkCallsMax calls
// running, whatever the number of requests: past that, it is unavailable
// without being asked, and the other addons still answer. Once its calls
// return, it is asked again. The healthy addon is checked by a request made
// after the wave: under -race, the wave's 48 requests at once can take longer
// than the addons' time limit, which is no business of this test.
func TestLinkCallsBounded(t *testing.T) {
	f := newLinksTest(t)
	f.addFile("cv", f.alexSpace, "", "cv.pdf", "cv")
	f.notes.own("a1", f.alex.ID, "One")
	f.link(f.alex.ID, "a1", "cv")
	stuck := &stuckTarget{release: make(chan struct{})}
	f.setAddons(LinkingAddon{ID: "notes", Target: f.notes}, LinkingAddon{ID: "stuck", Target: stuck})

	const requests = linkCallsMax + 16
	var wg sync.WaitGroup
	for range requests {
		wg.Go(func() {
			resp, err := f.srv.linksOn(context.Background(), f.alex.ID, "cv", true)
			if err != nil {
				t.Error(err)
				return
			}
			if !slices.Contains(resp.Unavailable, "stuck") {
				t.Errorf("links with a stuck addon = %+v, want it unavailable", resp)
			}
		})
	}
	wg.Wait()
	if n := stuck.calls.Load(); n > linkCallsMax {
		t.Errorf("a stuck addon was asked %d times by %d requests, want at most %d calls left running", n, requests, linkCallsMax)
	}
	// The stuck addon is saturated, so it is listed unavailable without being
	// asked, and the healthy one answers.
	resp, err := f.srv.linksOn(context.Background(), f.alex.ID, "cv", true)
	if err != nil || !slices.Equal(resp.Unavailable, []string{"stuck"}) || len(resp.Groups) != 1 || len(resp.Groups[0].Items) != 1 {
		t.Errorf("links with a stuck addon, after the wave = %+v, %v", resp, err)
	}
	if n := stuck.calls.Load(); n > linkCallsMax {
		t.Errorf("a saturated addon was asked again: %d calls, want at most %d", n, linkCallsMax)
	}

	close(stuck.release)
	deadline := time.Now().Add(10 * time.Second)
	for stuck.running.Load() > 0 || f.srv.linkCallsOf("stuck").Load() > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d calls still counted after the addon returned", f.srv.linkCallsOf("stuck").Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	before := stuck.calls.Load()
	resp, err = f.srv.linksOn(context.Background(), f.alex.ID, "cv", true)
	if err != nil || stuck.calls.Load() != before+1 || len(resp.Unavailable) != 0 {
		t.Errorf("once its calls returned, the addon is not asked again: %+v, %v", resp, err)
	}
}

// An object takes at most linksPerObjectMax links to nodes that still
// exist (ObjectLinks costs a few queries for each); linking it again to a
// node it is linked to stays a no-op, a node the person may not read is
// still not found, and witnesses of deleted nodes do not count.
func TestLinksPerObjectBounded(t *testing.T) {
	f := newLinksTest(t)
	alex := f.alex.ID
	f.addNode("many", f.alexSpace, "", "Many", true)
	f.exec(`WITH RECURSIVE k(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM k WHERE i < ?)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir) SELECT printf('m%04d', i), ?, 'many', printf('m%04d.txt', i), 0 FROM k`,
		linksPerObjectMax, f.alexSpace)
	f.exec(`INSERT INTO node_links (addon_id, object_id, node_id, space_id, created_by)
		SELECT 'notes', 'a1', id, ?, ? FROM nodes WHERE parent_id = 'many' AND id <> 'm0000' AND id <> 'm0001'`, f.alexSpace, alex)
	f.link(alex, "a1", "m0000") // the last one allowed
	f.link(alex, "a1", "m0002") // already linked: a no-op
	if err := f.srv.LinkNode(t.Context(), "notes", alex, "a1", "m0001"); !errors.Is(err, ErrTooManyLinks) {
		t.Errorf("link %d + 1 = %v, want ErrTooManyLinks", linksPerObjectMax, err)
	}
	f.addFile("cv", f.adminSpace, "", "cv.pdf", "c")
	f.refused(alex, "a1", "cv") // not readable: not found, as before
	f.link(alex, "a2", "m0001") // another object
	f.exec(`DELETE FROM nodes WHERE id = 'm0005'`)
	f.link(alex, "a1", "m0001") // a witness does not count
	if n := f.count(`SELECT count(*) FROM node_links WHERE object_id = 'a1'`); n != linksPerObjectMax+1 {
		t.Errorf("%d links of a1, want %d", n, linksPerObjectMax+1)
	}
}
