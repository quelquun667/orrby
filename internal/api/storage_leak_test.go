package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestStorageMemoLeavesRoomForOthers: one caller whose computations hang
// (a huge space, a slow disk), asking for folder after folder and leaving
// each request at once, holds at most storageUserRunningMax computations,
// and another caller's computation still runs at once: one account cannot
// take every computation of the server.
func TestStorageMemoLeavesRoomForOthers(t *testing.T) {
	var m storageMemo
	now := time.Now()
	gate := make(chan struct{})
	var started atomic.Int32
	hang := func(context.Context) (any, error) {
		started.Add(1)
		<-gate
		return nil, nil
	}
	t.Cleanup(func() { close(gate) })
	left, leave := context.WithCancel(t.Context())
	leave()
	for i := range 2 * storageRunningMax {
		_, _ = m.wait(left, now, storageKey{user: 1, space: 1, folder: strconv.Itoa(i)}, hang)
		if i < storageUserRunningMax {
			waitFor(t, "the computation started", func() bool { return int(started.Load()) == i+1 })
		}
	}
	time.Sleep(20 * time.Millisecond) // a computation past the bound would show by now
	if n := int(started.Load()); n != storageUserRunningMax {
		t.Errorf("%d computations under way for one caller, want %d", n, storageUserRunningMax)
	}
	within(t, 5*time.Second, "another caller's computation", func() {
		got, err := m.wait(t.Context(), now, storageKey{user: 2, space: 1}, func(context.Context) (any, error) { return 7, nil })
		if got != 7 || err != nil {
			t.Errorf("another caller got %v, %v", got, err)
		}
	})
}

// storageComputedAt is the one field of an answer that says when it was
// made, not what it holds.
var storageComputedAt = regexp.MustCompile(`"computedAt":"[^"]*"`)

// storageAnswers are the status and body of each path for one caller, with
// the answers kept for every account dropped first.
func storageAnswers(f *storageFixture, c *http.Cookie, paths []string) map[string]string {
	f.t.Helper()
	for _, id := range []int64{f.alex.ID, f.samID} {
		f.srv.storageMemo.forget(id)
	}
	out := map[string]string{}
	for _, p := range paths {
		rec := f.do(http.MethodGet, "/api/v1"+p, nil, withCookie(c))
		out[p] = fmt.Sprint(rec.Code, " ", storageComputedAt.ReplaceAllString(rec.Body.String(), `"computedAt":""`))
	}
	return out
}

// TestStorageAnswersBetrayNothingOutOfReach compares the answers of the
// three routes, byte for byte, before and after files land where the caller
// cannot go: a copy of pub.pdf (a duplicate of a file they see), a file of
// the size of a file they see that has no hash yet (vis.bin, v.mkv), a huge
// file, an old one, and a folder (GET /storage/folders of it must be the 404
// of a folder that does not exist). Nothing may change: no count, no byte,
// no group, no order, no `hashing`, no `partial`.
func TestStorageAnswersBetrayNothingOutOfReach(t *testing.T) {
	team := []string{"/storage/report?space=200", "/storage/report?space=200&olderThan=5y",
		"/storage/duplicates?space=200", "/storage/duplicates?space=200&cursor=o:0",
		"/storage/folders/public", "/storage/folders/secret", "/storage/folders/inbox", "/storage/folders/deep"}
	mount := []string{"/storage/report?space=100", "/storage/duplicates?space=100", "/storage/folders/deep"}
	type caller int
	const (
		alex caller = iota
		sam
	)
	for _, tc := range []struct {
		name    string
		space   int64
		parent  string
		after   string // SQL run on the new rows (ids h-%)
		callers []caller
		paths   []string
	}{
		{"a folder without access", 200, "secret", "", []caller{alex}, team},
		{"below a dead end that grants read again", 200, "open", "", []caller{alex}, team},
		{"a drop box", 200, "inbox", "", []caller{alex, sam}, team},
		{"a dot folder of a mounted space", 100, "cache", "", []caller{alex}, mount},
		{"the trash", 200, "public", `UPDATE nodes SET deleted_at = 1, trash_batch = 'hb' WHERE id LIKE 'h-%'`,
			[]caller{alex, sam}, team},
		{"nodes that cut inheritance and hide themselves", 200, "public",
			`UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id LIKE 'h-%'`, []caller{alex, sam}, team},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStorageFixture(t)
			now := f.now
			f.srv.now = func() time.Time { return now }
			at := now.Unix()
			put := func(id string, sp int64, parent, name string, size int64, sha string, updated int64) {
				var h any
				if sha != "" {
					h = sha
				}
				f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, sha256, created_at, updated_at)
					VALUES (?, ?, ?, ?, 0, ?, '', ?, ?, ?)`, id, sp, parent, name, size, h, updated, updated)
			}
			// Seen by both callers in both states: vis.bin, of a size no
			// other file has yet, and a drop box in Public.
			put("vis", 200, "public", "vis.bin", 777, "", at)
			f.addNode("inbox", 200, "public", "Inbox", true)
			f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 'inbox'`)
			f.grant("inbox", "drop")
			cookies := map[caller]*http.Cookie{alex: f.alexC, sam: f.samC}
			before := map[caller]map[string]string{}
			for _, c := range tc.callers {
				before[c] = storageAnswers(f, cookies[c], tc.paths)
			}

			f.addNode("deep", tc.space, tc.parent, "Deep", true)
			put("h-copy", tc.space, "deep", "copy.pdf", 2000, strings.Repeat("c", 64), at)
			put("h-twin", tc.space, tc.parent, "twin.bin", 777, "", at)
			put("h-mkv", tc.space, tc.parent, "twin.mkv", 600, "", at)
			put("h-huge", tc.space, "deep", "huge.iso", 1<<40, strings.Repeat("d", 64), at-10*366*86400)
			put("h-huge2", tc.space, tc.parent, "huge (2).iso", 1<<40, strings.Repeat("d", 64), at-10*366*86400)
			if tc.after != "" {
				f.exec(tc.after)
				f.exec(strings.ReplaceAll(tc.after, "'h-%'", "'deep'"))
			}
			for _, c := range tc.callers {
				after := storageAnswers(f, cookies[c], tc.paths)
				for _, p := range tc.paths {
					if after[p] != before[c][p] {
						t.Errorf("caller %d, %s changed:\nbefore %s\nafter  %s", c, p, before[c][p], after[p])
					}
				}
			}
		})
	}
}

// TestStorageReportQueuesGivenUpFilesOncePerDay: the worker drops the job of
// a file it gave up on (hashMaxAttempts) and leaves it without a hash; a
// computation must not queue it again at once, or the worker reads it in
// full again at every computation of every caller, endlessly. It is tried
// again a day later.
func TestStorageReportQueuesGivenUpFilesOncePerDay(t *testing.T) {
	f := newStorageFixture(t)
	now := f.now
	f.srv.now = func() time.Time { return now }
	jobs := func() int { return f.count(`SELECT count(*) FROM hash_jobs`) }
	f.duplicates(f.alexC, "") // queues q1 and q2, files of before 0.2
	if n := jobs(); n != 2 {
		t.Fatalf("%d jobs after the first report, want 2", n)
	}
	f.exec(`DELETE FROM hash_jobs`) // runHashJob's finish once it gives up
	for _, later := range []time.Duration{time.Minute, 2 * time.Minute, time.Hour} {
		now = f.now.Add(later)
		f.srv.storageMemo.forget(f.alex.ID)
		if d := f.duplicates(f.alexC, ""); d.Hashing != 0 {
			t.Errorf("%s later: hashing %d, want 0", later, d.Hashing)
		}
		if n := jobs(); n != 0 {
			t.Errorf("%s later: %d given-up files queued again", later, n)
		}
	}
	// A day later (the session would not last a day of the test clock).
	f.srv.storageQueued.mu.Lock()
	f.srv.storageQueued.at[f.alexSpace] = now.Add(-storageQueueEvery)
	f.srv.storageQueued.mu.Unlock()
	f.srv.storageMemo.forget(f.alex.ID)
	if d := f.duplicates(f.alexC, ""); d.Hashing != 2 || jobs() != 2 {
		t.Errorf("a day later: hashing %d, %d jobs; want 2 and 2", d.Hashing, jobs())
	}
}
