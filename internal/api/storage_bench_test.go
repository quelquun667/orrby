package api

import (
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/testdata/searchdata"
)

// storageBench reports whether the timed runs are asked for: with
// ORRBY_STORAGE_BENCH=1 the datasets have their full size and the times are
// checked (not under -race); without it, small ones only check that every
// route answers.
func storageBench() bool { return os.Getenv("ORRBY_STORAGE_BENCH") == "1" }

// timed runs one request and returns how long it took.
func timed(t *testing.T, f *filesTest, c *http.Cookie, path string) (time.Duration, *storageReportBody) {
	t.Helper()
	t0 := time.Now()
	rec := f.do(http.MethodGet, path, nil, withCookie(c))
	took := time.Since(t0)
	wantStatus(t, rec, http.StatusOK)
	if len(path) > len("/api/v1/storage/report") && path[:len("/api/v1/storage/report")] == "/api/v1/storage/report" {
		body := decodeAs[storageReportBody](t, rec)
		return took, &body
	}
	return took, nil
}

// One space of 100,000 files (#135: "a space of 100,000 files must not make
// the route slow"): Alex may read its root, a few folders cut inheritance
// or hide themselves, every other file has a hash and one in twenty is a
// copy, and the files of the last folders have no hash yet (as before 0.2).
func TestStorageReportOneLargeSpace(t *testing.T) {
	files, folders := 100_000, 5_000
	if !storageBench() {
		files, folders = 2_000, 100
	}
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.grant("", "read")
	r := rand.New(rand.NewPCG(135, 100)) //nolint:gosec // seeded: the same dataset each run
	t0 := time.Now()
	tx, err := f.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ins, err := tx.PrepareContext(t.Context(), `INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, sha256,
		updated_at, inherit_acl, hidden_without_access) VALUES (?, 200, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	for i := range folders {
		var parent any
		if i >= 20 {
			parent = fmt.Sprintf("d%d", r.IntN(i))
		}
		cut := i%97 == 5
		if _, err := ins.ExecContext(t.Context(), fmt.Sprintf("d%d", i), parent, fmt.Sprintf("Dossier %d", i), 1, 0, "", nil,
			now, !cut, cut); err != nil {
			t.Fatal(err)
		}
	}
	mimes := []string{"image/jpeg", "application/pdf", "video/mp4", "text/plain", "application/zip", ""}
	exts := []string{".jpg", ".pdf", ".mp4", ".txt", ".zip", ""}
	for i := range files {
		k := r.IntN(len(mimes))
		size := int64(1 + r.IntN(50_000_000))
		var sha any
		if i%2 == 0 {
			sha = fmt.Sprintf("%064x", i)
		}
		if i%20 == 0 && i > 0 {
			size, sha = 777_777, fmt.Sprintf("%064x", 7) // a copy
		}
		if _, err := ins.ExecContext(t.Context(), fmt.Sprintf("f%d", i), fmt.Sprintf("d%d", r.IntN(folders)),
			fmt.Sprintf("fichier-%d%s", i, exts[k]), 0, size, mimes[k], sha, now-int64(r.IntN(8*365))*86400, true, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	f.exec(`DELETE FROM hash_jobs`)
	t.Logf("dataset: %d files in %d folders, made in %v", files, folders, time.Since(t0).Round(time.Millisecond))

	f.srv.logger = slog.New(slog.NewTextHandler(t.Output(), nil)) // a 500 says why
	cold, rep := timed(t, f, f.alexC, "/api/v1/storage/report?space=200")
	warm, _ := timed(t, f, f.alexC, "/api/v1/storage/report?space=200&olderThan=5y")
	dups, _ := timed(t, f, f.alexC, "/api/v1/storage/duplicates?space=200")
	admin, all := timed(t, f, f.adminC, "/api/v1/storage/report?space=200")
	folder, _ := timed(t, f, f.alexC, "/api/v1/storage/folders/d0")
	t.Logf("report cold %v (%d of %d files reached, partial %v), kept %v, duplicates kept %v, admin cold %v (%d files), folder d0 cold %v; %d jobs queued",
		cold.Round(time.Millisecond), rep.TotalFiles, all.TotalFiles, rep.Partial, warm.Round(time.Microsecond),
		dups.Round(time.Microsecond), admin.Round(time.Millisecond), all.TotalFiles, folder.Round(time.Millisecond),
		f.count(`SELECT count(*) FROM hash_jobs`))
	if rep.Partial || all.Partial || all.TotalFiles != int64(files) || rep.TotalFiles >= all.TotalFiles || rep.TotalFiles == 0 {
		t.Errorf("Alex reaches %d files, the admin %d of %d (partial %v, %v)", rep.TotalFiles, all.TotalFiles, files, rep.Partial, all.Partial)
	}
	// About 1 s for 100,000 files in one space on 4 shared cores (measured
	// 2026-11-17: 1.05 s, the admin 1.01 s, folder d0 36 ms), then kept a
	// minute: the bound is the contract's, an answer before the 2 s cut.
	if storageBench() && !raceEnabled && (cold > storageBudgetDefault || admin > storageBudgetDefault || folder > time.Second) {
		t.Errorf("too slow: report %v, admin %v, folder %v", cold, admin, folder)
	}
}

// The issue's criterion: the search dataset (the S1 generator of
// internal/testdata) scaled to 200,000 nodes over five spaces, every space
// reported for three callers under 1 s.
func TestStorageReportSearchDataset(t *testing.T) {
	cfg := searchdata.Default
	cfg.Nodes, cfg.Queries = 200_000, 1
	if !storageBench() {
		cfg.Nodes, cfg.ACLEntries = 3000, 40
	}
	f := newFilesTest(t)
	samID := f.createUser(f.adminC, "sam", false)
	samC := sessionCookieOf(t, f.login("sam", userPassword, false))
	f.exec(`DELETE FROM spaces WHERE owner_id = ?`, samID)
	f.exec(`INSERT INTO groups (id, name) VALUES (601, 'g1'), (602, 'g2')`)
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (601, ?), (602, ?)`, f.alex.ID, samID)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (800, 'Team', 'managed'), (801, 'Clients', 'managed')`)
	f.exec(`INSERT INTO mounts (space_id, state, show_hidden) VALUES (?, 'ready', 0)`, f.mountedSpace)
	f.srv.openMount = func(int64) (space.Space, error) { return nil, nil }
	t0 := time.Now()
	ds, err := searchdata.Generate(t.Context(), f.db, cfg, searchdata.Spaces{
		Personal: [2]int64{f.alexSpace, f.adminSpace}, Shared: [2]int64{800, 801}, Mounted: f.mountedSpace,
		Users: []int64{f.alex.ID, f.admin.ID, samID}, Groups: []int64{601, 602},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("dataset: %d nodes (%d folders), made in %v", ds.Nodes, ds.Folders, time.Since(t0).Round(time.Millisecond))
	var slowest time.Duration
	for _, who := range []struct {
		name string
		c    *http.Cookie
	}{{"alex", f.alexC}, {"admin", f.adminC}, {"sam", samC}} {
		for _, sp := range []int64{f.alexSpace, f.adminSpace, 800, 801, f.mountedSpace} {
			path := fmt.Sprintf("/api/v1/storage/report?space=%d", sp)
			t0 := time.Now()
			rec := f.do(http.MethodGet, path, nil, withCookie(who.c))
			cold := time.Since(t0)
			if rec.Code == http.StatusNotFound {
				continue // a space this caller cannot open
			}
			wantStatus(t, rec, http.StatusOK)
			rep := decodeAs[storageReportBody](t, rec)
			if rep.Partial {
				t.Errorf("%s, %s: partial", who.name, path)
			}
			warm, _ := timed(t, f, who.c, fmt.Sprintf("/api/v1/storage/duplicates?space=%d", sp))
			slowest = max(slowest, cold)
			t.Logf("%s, space %d: %d files, %d B, first answer %v, duplicates kept %v", who.name, sp, rep.TotalFiles,
				rep.TotalBytes, cold.Round(time.Millisecond), warm.Round(time.Microsecond))
		}
	}
	t.Logf("slowest first report: %v", slowest.Round(time.Millisecond))
	if storageBench() && !raceEnabled && slowest > time.Second {
		t.Errorf("a report took %v, over 1 s", slowest)
	}
}
