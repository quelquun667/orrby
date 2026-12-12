package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/space"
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

// A run cut (a cancel, or Orrby stopping) leaves nothing it did not commit
// once Cleanup ran, the item a "replace" was to trash intact. A copy in one
// transaction leaves nothing, and the run after makes one copy; a chunked
// one keeps its first chunk under "Docs (2)", named in the result, and the
// run after a stop makes no second copy beside it.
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
			if chunk == 3 {
				kept := c.liveNamed(c.alexSpace, "dest", "Docs (2)")
				if len(kept) != 1 || c.n(`SELECT count(*) FROM nodes WHERE parent_id = ? AND deleted_at IS NULL`, kept[0]) != 2 {
					t.Fatalf("the first chunk is not kept: %v", kept)
				}
				rep, err := c.srv.copyResult(t.Context(), task.ID)
				if err != nil || rep.Copied != 2 || rep.Planned != 7 || fmt.Sprint(rep.Kept) != "[Docs (2)]" {
					t.Errorf("result %+v (%v), want 2 of 7 kept in Docs (2)", rep, err)
				}
				if err := c.runCopy(t.Context(), task); taskCode(err) != "interrupted" || !errors.Is(err, errCopyCut) {
					t.Fatalf("the run after a stop: %v", err)
				}
				if n := c.n(`SELECT count(*) FROM nodes WHERE parent_id = 'dest'`); n != 2 || c.deletedAt("old").Valid {
					t.Errorf("%d nodes in Dest, or the old one trashed, after the run after a stop", n)
				}
				return
			}
			if n := c.n(`SELECT count(*) FROM nodes WHERE parent_id = 'dest' OR name = 'Docs (2)'`); n != 1 {
				t.Errorf("%d nodes in Dest after the cleanup, want the old one", n)
			}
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
	// A copy to a space root has no output node: its result names the
	// space, for "Show" (C7 of REV98-C).
	root := c.queueCopy(copyRequest{IDs: []string{"f0"}, SpaceID: c.alexSpace})
	copyBeforeCommit = nil
	if err := c.runCopy(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	if rep, _ := c.srv.copyResult(t.Context(), root.ID); rep.SpaceID != c.alexSpace || len(rep.Items) != 1 {
		t.Errorf("result of a copy to the root: %+v", rep)
	}
}

// A copy being made that someone trashes stops at its next chunk
// (target_gone; Cleanup leaves it in the trash, kept nowhere else); one
// moved goes on where it is.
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
				if n := c.n(`SELECT count(*) FROM nodes WHERE name = 'Docs (2)' AND deleted_at IS NOT NULL`); n != 1 {
					t.Errorf("the trashed copy left the trash (%d)", n)
				}
				if rep, _ := c.srv.copyResult(t.Context(), task.ID); len(rep.Kept) != 0 || rep.Copied != 2 {
					t.Errorf("result %+v, want 2 copied, none kept", rep)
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

// A file someone moved into a chunked copy while it was made stays after a
// cancel and Cleanup, and so does the copy (REV98-B, 1 of PR #109).
func TestCopyCutKeepsWhatWasMovedIn(t *testing.T) {
	c := newCopyTest(t)
	c.bigFolder(7)
	c.addFile("mine", c.alexSpace, "", "Mine.txt", "precious")
	copyChunk = 3
	t.Cleanup(func() { copyChunk = 2000 })
	task := c.queueCopy(copyRequest{IDs: []string{"docs"}, SpaceID: c.alexSpace, ParentID: ptr("dest"),
		OnConflict: map[string]string{"docs": "keep_both"}})
	ctx, cancel := context.WithCancel(t.Context())
	var copyID string
	withCopyHook(t, func(_ context.Context, done int) {
		if done != 3 {
			return
		}
		ids := c.liveNamed(c.alexSpace, "dest", "Docs (2)")
		if len(ids) != 1 {
			t.Fatalf("the copy being made is not visible: %v", ids)
		}
		copyID = ids[0]
		c.exec(`UPDATE nodes SET parent_id = ? WHERE id = 'mine'`, copyID)
		cancel()
	})
	if err := c.runCopy(ctx, task); err == nil {
		t.Fatal("a cancelled run succeeded")
	}
	if err := (copyKind{s: c.srv}).Cleanup(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if n := c.n(`SELECT count(*) FROM nodes WHERE id = 'mine' AND parent_id = ? AND deleted_at IS NULL`, copyID); n != 1 {
		t.Errorf("Mine.txt, moved into the copy being made, is gone after Cleanup (%d)", n)
	}
	if c.content(c.alexSpace, copyID, "Mine.txt") != "precious" {
		t.Error("Mine.txt lost its content")
	}
	if n := c.n(`SELECT count(*) FROM nodes WHERE parent_id = ? AND deleted_at IS NULL`, copyID); n != 3 {
		t.Errorf("%d items in the copy kept, want its 2 files and Mine.txt", n)
	}
	// Cleanup again (the queue may call it twice): nothing changes.
	if err := (copyKind{s: c.srv}).Cleanup(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if rep, _ := c.srv.copyResult(t.Context(), task.ID); fmt.Sprint(rep.Kept) != "[Docs (2)]" || rep.Copied != 2 {
		t.Errorf("result %+v", rep)
	}
}

// A file moved out of its folder while a task copies (maybe under a
// folder hidden from the caller) is skipped as gone, not copied from where
// it went (REV98-A, 2 of PR #109).
func TestCopySkipsAFileMovedMeanwhile(t *testing.T) {
	c := newCopyTest(t)
	c.bigFolder(7)
	c.addNode("away", c.alexSpace, "", "Away", true)
	copyChunk = 3
	t.Cleanup(func() { copyChunk = 2000 })
	task := c.queueCopy(copyRequest{IDs: []string{"docs"}, SpaceID: c.alexSpace, ParentID: ptr("dest"),
		OnConflict: map[string]string{"docs": "keep_both"}})
	withCopyHook(t, func(_ context.Context, done int) {
		if done == 3 { // before the files of the last chunk are read
			c.exec(`UPDATE nodes SET parent_id = 'away' WHERE id = 'f6'`)
		}
	})
	if err := c.runCopy(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	ids := c.liveNamed(c.alexSpace, "dest", "Docs (2)")
	if len(ids) != 1 || c.n(`SELECT count(*) FROM nodes WHERE parent_id = ?`, ids[0]) != 6 || len(c.liveNamed(c.alexSpace, ids[0], "006.txt")) != 0 {
		t.Fatalf("copy %v: the file moved away was copied", ids)
	}
	rep, _ := c.srv.copyResult(t.Context(), task.ID)
	if fmt.Sprint(rep.Skipped) != "[{006.txt gone}]" {
		t.Errorf("skipped %v", rep.Skipped)
	}
}

// Run refuses an account disabled or deleted since the request before it
// reads or writes anything (not only at the commit), as forbidden: a
// deleted one is no "source_gone" (REV98-A, 3 of PR #109).
func TestCopyRunRefusesAGoneOrDisabledAccount(t *testing.T) {
	c := newCopyTest(t)
	c.bigFolder(2)
	task := c.queueCopy(copyRequest{IDs: []string{"docs"}, SpaceID: c.alexSpace, ParentID: ptr("dest"),
		OnConflict: map[string]string{"docs": "keep_both"}})
	reached := false
	withCopyHook(t, func(context.Context, int) { reached = true })
	c.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, c.alex.ID)
	if err := c.runCopy(t.Context(), task); taskCode(err) != "forbidden" {
		t.Fatalf("disabled: %v", err)
	}
	if reached || c.n(`SELECT count(*) FROM node_events WHERE type = 'create' AND user_id = ?`, c.alex.ID) != 0 {
		t.Error("the copy of a disabled account was made up to its commit")
	}
	c.exec(`UPDATE users SET disabled = 0 WHERE id = ?`, c.alex.ID)
	gone := task
	gone.Owner = addon.UserID(c.alex.ID + 1000)
	if err := c.runCopy(t.Context(), gone); taskCode(err) != "forbidden" {
		t.Fatalf("deleted: %v", err)
	}
	if reached {
		t.Error("the copy of a deleted account was made up to its commit")
	}
}

// fakeStager records what a copy does in a mounted space (the signatures
// of space.Stage and MountedSpace.Write); taken names answer ErrExists.
type fakeStager struct {
	aborted, calls []string
	taken          map[string]bool
}

type fakeStage struct {
	f  *fakeStager
	id string
}

func (f *fakeStager) CopyStage(_ context.Context, dir, id string) (copyStage, error) {
	f.calls = append(f.calls, "stage "+id)
	return fakeStage{f: f, id: dir + "|" + id}, nil
}

func (f *fakeStager) Write(_ context.Context, _ space.Ref, name string, r io.Reader, _ space.WriteOptions) (space.Ref, space.Entry, error) {
	if f.taken[name] {
		return space.Ref{}, space.Entry{}, space.ErrExists
	}
	n, err := io.Copy(io.Discard, r)
	f.calls = append(f.calls, "write "+name)
	return space.Ref{Path: name}, space.Entry{Size: n}, err
}

func (s fakeStage) Mkdir(_ context.Context, rel string, _ time.Time) (space.Entry, error) {
	s.f.calls = append(s.f.calls, "mkdir "+rel)
	return space.Entry{}, nil
}

func (s fakeStage) Write(_ context.Context, rel string, r io.Reader, _ time.Time) (space.Entry, error) {
	n, err := io.Copy(io.Discard, r)
	s.f.calls = append(s.f.calls, "put "+rel)
	return space.Entry{Size: n}, err
}

func (s fakeStage) Commit(name string) error {
	if s.f.taken[name] {
		return space.ErrExists
	}
	s.f.calls = append(s.f.calls, "commit "+name)
	return nil
}

func (s fakeStage) Abort() error {
	s.f.aborted = append(s.f.aborted, s.id)
	return nil
}

func withFakeStager(t *testing.T, fs *fakeStager) {
	old := copyStagerFor
	copyStagerFor = func(*Server, int64) (copyStager, error) { return fs, nil }
	t.Cleanup(func() { copyStagerFor = old })
}

// Into a mounted space: one stage per copied folder (the stage is the
// folder itself, rel ""), a file alone through the space's Write, and a
// name taken on the disk (ErrExists) takes the next one.
func TestCopyIntoAMountedSpaceStagesEachFolder(t *testing.T) {
	c := newCopyTest(t)
	fs := &fakeStager{taken: map[string]bool{"Docs": true, "b.txt": true}}
	withFakeStager(t, fs)
	c.addNode("docs", c.alexSpace, "", "Docs", true)
	c.addNode("sub", c.alexSpace, "docs", "Sub", true)
	c.addFile("da", c.alexSpace, "docs", "a.txt", "aaa")
	c.addFile("sc", c.alexSpace, "sub", "c.txt", "cc")
	c.addFile("b", c.alexSpace, "", "b.txt", "b")
	sp, err := c.srv.q.GetSpace(t.Context(), c.mountedSpace)
	if err != nil {
		t.Fatal(err)
	}
	plan := copyPlan{target: folderAccess{Space: sp}}
	for _, ids := range [][]string{{"docs", "sub", "da", "sc"}, {"b"}} {
		na, err := accessNode(t.Context(), c.srv.q, c.alex, ids[0])
		if err != nil {
			t.Fatal(err)
		}
		top := copyTop{src: na}
		for _, id := range ids {
			n, err := c.srv.q.GetNode(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			top.nodes = append(top.nodes, n)
		}
		plan.tops = append(plan.tops, top)
	}
	run := c.srv.newCopyRun(c.alex, plan, "m1", 0, nil)
	if err := run.toMounted(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := "[stage m1-0 mkdir  mkdir Sub put a.txt put Sub/c.txt commit Docs (2) write b (2).txt]"
	if got := fmt.Sprint(fs.calls); got != want {
		t.Errorf("calls %s\nwant  %s", got, want)
	}
	if run.rep.Copied != 3 || run.rep.Bytes != 6 || len(fs.aborted) != 0 {
		t.Errorf("copied %d, %d bytes, aborted %v", run.rep.Copied, run.rep.Bytes, fs.aborted)
	}
}

// A stop of Orrby between the last transaction and the end of the task: the
// queue runs Cleanup, then Run again, which copies nothing again (the last
// transaction wrote that the copy is whole). A managed copy writes nothing
// after its last transaction, so a run to its end leaves what such a stop
// would.
func TestCopyStopAfterTheLastCommit(t *testing.T) {
	for _, chunk := range []int{2000, 3} {
		t.Run(fmt.Sprint("chunk ", chunk), func(t *testing.T) {
			c := newCopyTest(t)
			c.bigFolder(7)
			copyChunk = chunk
			t.Cleanup(func() { copyChunk = 2000 })
			task := c.queueCopy(copyRequest{IDs: []string{"docs"}, SpaceID: c.alexSpace, ParentID: ptr("dest"),
				OnConflict: map[string]string{"docs": "replace"}})
			if err := c.runCopy(t.Context(), task); err != nil {
				t.Fatal(err)
			}
			nodes, events := c.n(`SELECT count(*) FROM nodes`), c.n(`SELECT count(*) FROM node_events`)
			task.Attempt = 2
			if err := (copyKind{s: c.srv}).Cleanup(t.Context(), task); err != nil {
				t.Fatal(err)
			}
			if err := c.runCopy(t.Context(), task); err != nil {
				t.Fatal(err)
			}
			ids := c.liveNamed(c.alexSpace, "dest", "Docs")
			if c.n(`SELECT count(*) FROM nodes`) != nodes || c.n(`SELECT count(*) FROM node_events`) != events || len(ids) != 1 ||
				c.n(`SELECT count(*) FROM nodes WHERE parent_id = ?`, ids[0]) != 7 {
				t.Fatalf("copied again: %d nodes (was %d), copies %v", c.n(`SELECT count(*) FROM nodes`), nodes, ids)
			}
			var rep copyReport
			row, err := c.srv.q.GetTask(t.Context(), task.ID)
			if err != nil || json.Unmarshal([]byte(row.Result.String), &rep) != nil {
				t.Fatal(err, row.Result)
			}
			if !rep.Done || rep.Copied != 7 || len(rep.Items) != 1 || rep.Items[0].ID != ids[0] || len(rep.Partial) != 0 {
				t.Errorf("report %+v", rep)
			}
		})
	}
}

// The cleanup of a copy into a mounted space removes its stages.
func TestCopyCleanupRemovesTheStages(t *testing.T) {
	c := newCopyTest(t)
	fs := &fakeStager{}
	withFakeStager(t, fs)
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
