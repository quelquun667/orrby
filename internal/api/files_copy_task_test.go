package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/tasks"
)

// queueCopy records a files.copy task of alex for req, without running it.
func (c *copyTest) queueCopy(req copyRequest) addon.Task {
	c.t.Helper()
	params, err := encodeCopyParams(copyParamsOf(req))
	if err != nil {
		c.t.Fatal(err)
	}
	row, err := c.srv.tasks.Enqueue(c.t.Context(), tasks.Request{Owner: c.alex.ID, Kind: copyKindName, InputNodeID: req.IDs[0], Params: params})
	if err != nil {
		c.t.Fatal(err)
	}
	return addon.Task{ID: row.ID, Owner: addon.UserID(c.alex.ID), Kind: copyKindName, Params: params, Attempt: 1}
}

func (c *copyTest) runCopy(ctx context.Context, task addon.Task) error {
	_, err := copyKind{s: c.srv}.Run(ctx, task, func(float64) {})
	return err
}

func taskCode(err error) string {
	var te *addon.TaskError
	if errors.As(err, &te) {
		return te.Code
	}
	return fmt.Sprint(err)
}

// A docs folder of 1 + n files and a destination holding "Docs" already.
func (c *copyTest) bigFolder(n int) {
	c.addNode("docs", c.alexSpace, "", "Docs", true)
	for i := range n {
		c.addFile(fmt.Sprint("f", i), c.alexSpace, "docs", fmt.Sprintf("%03d.txt", i), fmt.Sprint("content ", i))
	}
	c.addNode("dest", c.alexSpace, "", "Dest", true)
	c.addFile("old", c.alexSpace, "dest", "Docs", "the old one")
}

// More than copySyncFiles files: a task (202), made by its Run.
func TestCopyLargeIsATask(t *testing.T) {
	c := newCopyTest(t)
	c.bigFolder(copySyncFiles + 1)
	rec := c.post(c.alexC, map[string]any{"ids": []string{"docs"}, "spaceId": c.alexSpace, "parentId": "dest",
		"onConflict": map[string]string{"docs": "keep_both"}})
	wantStatus(t, rec, http.StatusAccepted)
	got := decodeAs[struct {
		Task struct {
			ID   int64  `json:"id"`
			Kind string `json:"kind"`
		}
	}](t, rec)
	if got.Task.Kind != copyKindName || c.n(`SELECT count(*) FROM nodes WHERE parent_id = 'dest'`) != 1 {
		t.Fatalf("task %+v", got.Task)
	}
	row, err := c.srv.q.GetTask(t.Context(), got.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	task := addon.Task{ID: row.ID, Owner: addon.UserID(c.alex.ID), Kind: copyKindName, Params: []byte(row.Params), Attempt: 1}
	if err := c.runCopy(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	ids := c.liveNamed(c.alexSpace, "dest", "Docs (2)")
	if len(ids) != 1 || c.n(`SELECT count(*) FROM nodes WHERE parent_id = ?`, ids[0]) != copySyncFiles+1 {
		t.Fatalf("copy %v", ids)
	}
	if c.content(c.alexSpace, ids[0], "100.txt") != "content 100" {
		t.Error("a file of the copy differs")
	}
}

// Run reads the account again: one disabled since the request copies nothing.
func TestCopyRunChecksTheRightsAgain(t *testing.T) {
	c := newCopyTest(t)
	c.bigFolder(2)
	task := c.queueCopy(copyRequest{IDs: []string{"docs"}, SpaceID: c.alexSpace, ParentID: ptr("dest"),
		OnConflict: map[string]string{"docs": "keep_both"}})
	c.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, c.alex.ID)
	if err := c.runCopy(t.Context(), task); taskCode(err) != "forbidden" {
		t.Fatalf("run: %v", err)
	}
	if c.n(`SELECT count(*) FROM nodes WHERE parent_id = 'dest'`) != 1 {
		t.Error("a disabled account copied")
	}
	// A source the account may no longer see when the run comes.
	c.exec(`UPDATE users SET disabled = 0 WHERE id = ?`, c.alex.ID)
	c.newTeamSpace()
	c.addFile("tfile", 200, "", "team.txt", "team")
	task = c.queueCopy(copyRequest{IDs: []string{"tfile"}, SpaceID: c.alexSpace, ParentID: ptr("dest")})
	c.exec(`DELETE FROM acl_entries WHERE principal_id = ?`, c.alex.ID)
	if err := c.runCopy(t.Context(), task); taskCode(err) != "source_gone" {
		t.Fatalf("run after the right went: %v", err)
	}
	if len(c.liveNamed(c.alexSpace, "dest", "team.txt")) != 0 {
		t.Error("a source no longer readable was copied")
	}
}

// A run cut (a cancel, or Orrby stopping) leaves nothing once Cleanup ran,
// the item a "replace" was to trash intact; the run after makes one copy.
func TestCopyCutThenAgain(t *testing.T) {
	for _, chunk := range []int{2000, 3} {
		t.Run(fmt.Sprint("chunk ", chunk), func(t *testing.T) {
			c := newCopyTest(t)
			c.bigFolder(7) // 8 nodes: 3 chunks of 3 at most
			copyChunk = chunk
			t.Cleanup(func() { copyChunk = 2000 })
			task := c.queueCopy(copyRequest{IDs: []string{"docs"}, SpaceID: c.alexSpace, ParentID: ptr("dest"),
				OnConflict: map[string]string{"docs": "replace"}})
			ctx, cancel := context.WithCancel(t.Context())
			var keys []string
			withCopyHook(t, func(_ context.Context, done int) {
				if done > 0 || chunk > 8 {
					rows, _ := c.db.QueryContext(t.Context(), `SELECT object_key FROM upload_intents WHERE upload_id = ?`, copyIntent(copyTaskID(task.ID)))
					for rows.Next() {
						var k string
						_ = rows.Scan(&k)
						keys = append(keys, k)
					}
					_ = rows.Close()
					cancel()
				}
			})
			if err := c.runCopy(ctx, task); err == nil {
				t.Fatal("a cancelled run succeeded")
			}
			if c.deletedAt("old").Valid {
				t.Fatal("the item to replace went to the trash before the end")
			}
			if err := (copyKind{s: c.srv}).Cleanup(t.Context(), task); err != nil {
				t.Fatal(err)
			}
			if n := c.n(`SELECT count(*) FROM nodes WHERE parent_id = 'dest' OR name = 'Docs (2)'`); n != 1 {
				t.Errorf("%d nodes in Dest after the cleanup, want the old one", n)
			}
			if c.n(`SELECT count(*) FROM upload_intents`) != 0 || len(keys) == 0 {
				t.Errorf("intents left, or none seen (%d)", len(keys))
			}
			for _, k := range keys {
				if !c.blobGone(k) {
					t.Errorf("object %s left", k)
				}
			}
			copyBeforeCommit = nil
			task.Attempt = 2
			if err := c.runCopy(t.Context(), task); err != nil {
				t.Fatal(err)
			}
			ids := c.liveNamed(c.alexSpace, "dest", "Docs")
			if len(ids) != 1 || ids[0] == "old" || c.n(`SELECT count(*) FROM nodes WHERE parent_id = ?`, ids[0]) != 7 {
				t.Fatalf("after the run again: %v", ids)
			}
			if !c.deletedAt("old").Valid || c.n(`SELECT count(*) FROM nodes WHERE name LIKE 'Docs (%'`) != 0 {
				t.Error("the old one is not in the trash, or a second copy stayed")
			}
		})
	}
}

// A copy larger than copyChunk shows chunk by chunk under a free name, with
// a pause between two chunks; "replace" happens in the last transaction.
func TestCopyChunks(t *testing.T) {
	c := newCopyTest(t)
	c.bigFolder(7)
	copyChunk, purgeYield = 3, 40*time.Millisecond
	t.Cleanup(func() { copyChunk, purgeYield = 2000, 100*time.Millisecond })
	task := c.queueCopy(copyRequest{IDs: []string{"docs"}, SpaceID: c.alexSpace, ParentID: ptr("dest"),
		OnConflict: map[string]string{"docs": "replace"}})
	var at []time.Time
	var seen []int
	withCopyHook(t, func(_ context.Context, done int) {
		at = append(at, time.Now())
		if done > 0 {
			ids := c.liveNamed(c.alexSpace, "dest", "Docs (2)")
			if len(ids) == 1 {
				seen = append(seen, c.n(`SELECT count(*) FROM nodes WHERE parent_id = ?`, ids[0]))
			}
			if c.deletedAt("old").Valid {
				t.Errorf("the old one trashed before the last chunk (at %d)", done)
			}
		}
	})
	if err := c.runCopy(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(seen) != "[2 5]" {
		t.Errorf("files seen in the copy while it was made: %v, want [2 5]", seen)
	}
	for i := 1; i < len(at); i++ {
		if gap := at[i].Sub(at[i-1]); gap < purgeYield {
			t.Errorf("chunk %d began %v after the one before, under the pause %v", i, gap, purgeYield)
		}
	}
	ids := c.liveNamed(c.alexSpace, "dest", "Docs")
	if len(ids) != 1 || ids[0] == "old" || !c.deletedAt("old").Valid {
		t.Fatalf("Docs in Dest: %v", ids)
	}
	if n := c.n(`SELECT count(*) FROM node_events WHERE node_id = ? AND type = 'rename'`, ids[0]); n != 1 {
		t.Errorf("%d renames recorded", n)
	}
	row, _ := c.srv.q.GetTask(t.Context(), task.ID)
	if !row.Result.Valid || len(row.Result.String) == 0 || strings.Contains(row.Result.String, "partial") {
		t.Errorf("result %q", row.Result.String)
	}
}

// A copy being made that someone trashes stops at its next chunk
// (target_gone, then Cleanup removes it); one moved goes on where it is.
func TestCopyChunksUnderAMovedOrTrashedCopy(t *testing.T) {
	for _, trash := range []bool{true, false} {
		t.Run(map[bool]string{true: "trashed", false: "moved"}[trash], func(t *testing.T) {
			c := newCopyTest(t)
			c.bigFolder(7)
			c.addNode("away", c.alexSpace, "", "Away", true)
			copyChunk = 3
			t.Cleanup(func() { copyChunk = 2000 })
			task := c.queueCopy(copyRequest{IDs: []string{"docs"}, SpaceID: c.alexSpace, ParentID: ptr("dest"),
				OnConflict: map[string]string{"docs": "keep_both"}})
			withCopyHook(t, func(_ context.Context, done int) {
				if done != 3 {
					return
				}
				if trash {
					c.exec(`UPDATE nodes SET deleted_at = 1 WHERE name = 'Docs (2)'`)
				} else {
					c.exec(`UPDATE nodes SET parent_id = 'away' WHERE name = 'Docs (2)'`)
				}
			})
			err := c.runCopy(t.Context(), task)
			if trash {
				if taskCode(err) != "target_gone" {
					t.Fatalf("run: %v", err)
				}
				if err := (copyKind{s: c.srv}).Cleanup(t.Context(), task); err != nil {
					t.Fatal(err)
				}
				if n := c.n(`SELECT count(*) FROM nodes WHERE name = 'Docs (2)'`); n != 0 {
					t.Errorf("the trashed copy stayed (%d)", n)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			ids := c.liveNamed(c.alexSpace, "away", "Docs (2)")
			if len(ids) != 1 || c.n(`SELECT count(*) FROM nodes WHERE parent_id = ?`, ids[0]) != 7 {
				t.Errorf("moved copy %v", ids)
			}
		})
	}
}

// fakeStager records the stages a cleanup removes.
type fakeStager struct{ aborted []string }

type fakeStage struct {
	f  *fakeStager
	id string
}

func (f *fakeStager) CopyStage(_ context.Context, dir, id string) (copyStage, error) {
	return fakeStage{f: f, id: dir + "|" + id}, nil
}
func (fakeStage) Mkdir(string) error { return nil }
func (fakeStage) Write(context.Context, string, io.Reader) (int64, error) {
	return 0, nil
}
func (fakeStage) Commit(string) error { return nil }
func (s fakeStage) Abort() error {
	s.f.aborted = append(s.f.aborted, s.id)
	return nil
}

// The cleanup of a copy into a mounted space removes its stages.
func TestCopyCleanupRemovesTheStages(t *testing.T) {
	c := newCopyTest(t)
	fs := &fakeStager{}
	copyStagerFor = func(*Server, int64) (copyStager, error) { return fs, nil }
	t.Cleanup(func() {
		copyStagerFor = func(s *Server, id int64) (copyStager, error) {
			ms, err := s.openMount(id)
			if err != nil {
				return nil, errSpaceOffline
			}
			st, ok := ms.(copyStager)
			if !ok {
				return nil, errNotImplemented
			}
			return st, nil
		}
	})
	c.addNode("mdir", c.mountedSpace, "", "Films", true)
	c.exec(`UPDATE nodes SET rel_path = 'Films' WHERE id = 'mdir'`)
	params, _ := encodeCopyParams(copyParams{IDs: []string{"a", "b"}, Space: c.mountedSpace, Parent: "mdir"})
	if err := (copyKind{s: c.srv}).Cleanup(t.Context(), addon.Task{ID: 7, Params: params}); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(fs.aborted) != "[Films|t7-0 Films|t7-1]" {
		t.Errorf("stages removed: %v", fs.aborted)
	}
}
