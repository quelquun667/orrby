package db

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
)

// Migration 44 (1.12.0): the encryption of the files. It only adds: a
// database of 43, filled as a 1.11.1 one, keeps every row and gets one
// files_crypt row in state off. Its CHECKs and triggers refuse what the
// state machine does not have, with their own text; its queries read the
// six lists of the storage move with this pass's tables. Down removes all
// it added. Through the real goose: the triggers' StatementBegin.
func TestFilesCryptMigration(t *testing.T) {
	ctx := t.Context()
	db, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	p, err := newProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	// 1. A 1.11.1 database (schema 43), one row in each table that names an
	// object, and settings.
	if _, err := p.UpTo(ctx, 43); err != nil {
		t.Fatal(err)
	}
	k1, k2, k3, e1 := smKey(1), smKey(2), smKey(3), smKey(4)
	h1, h2, a1, u1, p1 := smKey(5), smKey(6), smKey(7), smKey(8), smKey(9)
	t1 := "thumbs/" + smKey(10)
	m1 := "mthumbs/" + smKey(11)
	sum := func(c string) string { return strings.Repeat(c, 64) }
	mustExec(t, db,
		`INSERT INTO users (id, username, password_hash, is_admin, disabled) VALUES (1, 'admin', 'x', 1, 0)`,
		`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 1)`,
		`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('d', 1, 'Docs', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key, sha256) VALUES ('n1', 1, 'd', 'a.txt', 0, 100, '`+k1+`', '`+sum("a")+`')`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES ('n2', 1, 'd', 'b.txt', 0, 200, '`+k2+`')`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key, deleted_at) VALUES ('n3', 1, 'd', 'c.txt', 0, 300, '`+k3+`', 5)`,
		`INSERT INTO thumbnails (node_id, size, object_key) VALUES ('n1', 256, '`+t1+`'), ('n2', 256, '`+m1+`')`,
		`INSERT INTO node_events (node_id, space_id, type, object_key, size) VALUES ('n1', 1, 'create', '`+k1+`', 100)`,
		`INSERT INTO node_events (node_id, space_id, type, object_key, size) VALUES ('n2', 1, 'update', '`+e1+`', 50)`,
		`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES ('`+h1+`', 'n1', 1, 10, 1), ('`+h2+`', 'gone', 1, 20, 1)`,
		`INSERT INTO node_history (node_id, space_id, kind, name, is_dir, size, mime, object_key, sha256, created_at, modified_at, trashed, narrowed)
			VALUES ('n1', 1, 'content', 'a.txt', 0, 10, 'text/plain', '`+h1+`', '`+sum("b")+`', 1, 1, 0, 0)`,
		`INSERT INTO addon_blobs (addon_id, key, owner_id, object_key, size, sha256, created_at) VALUES ('notes', 'x', 1, '`+a1+`', 30, '`+sum("c")+`', 1)`,
		`INSERT INTO upload_intents (object_key, upload_id, since) VALUES ('`+u1+`', 'u', 1)`,
		`INSERT INTO pending_blob_deletes (object_key, since) VALUES ('`+p1+`', 1), ('`+m1+`', 1)`,
		`INSERT INTO settings (key, value) VALUES ('storage_backend', 's3'), ('storage.s3.endpoint', 'https://s3.example.test'),
			('storage.s3.region', 'eu'), ('storage.s3.bucket', 'orrby-files'), ('storage.s3.prefix', 'orrby/'), ('storage.s3.path_style', 'false')`,
	)
	master := func() []string {
		t.Helper()
		return queryStrings(t, db, `SELECT type || '|' || name || '|' || coalesce(sql, '') FROM sqlite_master
			WHERE name <> 'goose_db_version' ORDER BY 1`)
	}
	schema43 := master()
	before, cols := tableDump(t, db, nil)

	// 2. Up: every line of the schema and every row are kept; one row, off.
	if _, err := p.UpTo(ctx, 44); err != nil {
		t.Fatal(err)
	}
	schema44 := master()
	for _, line := range schema43 {
		if !slices.Contains(schema44, line) {
			t.Errorf("lost or changed through the migration: %s", line)
		}
	}
	after, _ := tableDump(t, db, cols)
	for table, rows := range before {
		if after[table] != rows {
			t.Errorf("table %s changed through the migration:\nbefore\n%s\nafter\n%s", table, rows, after[table])
		}
	}
	q := store.New(db)
	fc, err := q.GetFilesCrypt(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if fc.ID != 1 || fc.State != "off" || fc.KeyID != "" || fc.PassID != 0 || fc.Paused != 0 || fc.PauseReason != "" ||
		fc.RecoveryShownAt.Valid || fc.StartedAt.Valid || fc.FinishedAt.Valid {
		t.Errorf("files_crypt after the migration: %+v", fc)
	}
	if n := count(t, db, `SELECT count(*) FROM files_crypt`); n != 1 {
		t.Errorf("files_crypt: %d rows, want 1", n)
	}
	for _, table := range []string{"files_crypt_keys", "files_crypt_problems", "files_crypt_inflight"} {
		if n := count(t, db, `SELECT count(*) FROM `+table); n != 0 {
			t.Errorf("%s: %d rows, want none", table, n)
		}
	}
	if n := count(t, db, `SELECT count(*) FROM pragma_table_info('files_crypt') WHERE name = 'current_key'`); n != 0 {
		t.Error("files_crypt has a current_key column")
	}

	refused := func(stmt, text string) {
		t.Helper()
		_, err := db.ExecContext(ctx, stmt)
		if err == nil || !strings.Contains(err.Error(), text) {
			t.Errorf("%s: %v, want %q", stmt, err, text)
		}
	}
	const check, steps = "CHECK constraint failed", "files_crypt: state change not allowed"
	state := func() string {
		t.Helper()
		got, err := q.GetFilesCrypt(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return got.State
	}

	// 3. Refusals, each with its own text.
	refused(`INSERT INTO files_crypt (id) VALUES (2)`, check)
	refused(`DELETE FROM files_crypt`, "files_crypt: the row is kept")
	refused(`UPDATE files_crypt SET key_id = 'abc'`, check)
	refused(`UPDATE files_crypt SET state = 'encrypting'`, check) // no key
	refused(`UPDATE files_crypt SET paused = 1, pause_reason = 'admin'`, check)
	refused(`UPDATE files_crypt SET pause_reason = 'admin'`, check)
	refused(`UPDATE files_crypt SET state = 'other'`, steps)
	const key = "9e4d0b08ef4dbef7"
	if n, err := q.SetFilesCryptKey(ctx, store.SetFilesCryptKeyParams{KeyID: key, Now: 2}); err != nil || n != 1 {
		t.Fatalf("SetFilesCryptKey: %d, %v", n, err)
	}
	for _, to := range []string{"on", "decrypting"} {
		refused(`UPDATE files_crypt SET state = '`+to+`'`, steps)
	}
	mustExec(t, db, `INSERT INTO files_crypt_problems (pass_id, object_key, kind, found_at) VALUES (1, 'x', 'missing', 1)`)
	refused(`INSERT INTO files_crypt_problems (pass_id, object_key, kind, found_at) VALUES (1, 'y', 'other', 1)`, check)
	mustExec(t, db, `DELETE FROM files_crypt_problems`)

	// 4. The steps of the machine, and the turns back.
	start := func(from, to string) {
		t.Helper()
		if n, err := q.StartFilesCryptPass(ctx, store.StartFilesCryptPassParams{To: to, Now: 10, From: from}); err != nil || n != 1 {
			t.Fatalf("StartFilesCryptPass %s -> %s: %d, %v", from, to, n, err)
		}
	}
	finish := func(from, to string) {
		t.Helper()
		pass, err := q.GetFilesCrypt(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := q.FinishFilesCryptPass(ctx, store.FinishFilesCryptPassParams{To: to, Now: 20, From: from, PassID: pass.PassID}); err != nil || n != 1 {
			t.Fatalf("FinishFilesCryptPass %s -> %s: %d, %v", from, to, n, err)
		}
	}
	if n, err := q.StartFilesCryptPass(ctx, store.StartFilesCryptPassParams{To: "encrypting", Now: 10, From: "on"}); err != nil || n != 0 {
		t.Fatalf("a pass from the wrong state: %d, %v", n, err)
	}
	start("off", "encrypting")
	if err := q.SetFilesCryptProgress(ctx, store.SetFilesCryptProgressParams{ObjectsDone: 3, BytesDone: 4, VersionsRemoved: 5, VersionsKept: 6, Now: 11}); err != nil {
		t.Fatal(err)
	}
	if n, err := q.PauseFilesCrypt(ctx, "problems"); err != nil || n != 1 {
		t.Fatalf("PauseFilesCrypt: %d, %v", n, err)
	}
	if n, err := q.SetFilesCryptKey(ctx, store.SetFilesCryptKeyParams{KeyID: "", Now: 2}); err != nil || n != 0 {
		t.Fatalf("SetFilesCryptKey outside off: %d, %v", n, err)
	}
	refused(`UPDATE files_crypt SET state = 'on', paused = 1`, check) // paused only in a pass
	start("encrypting", "decrypting")                                 // 9a
	if got, _ := q.GetFilesCrypt(ctx); got.PassID != 2 || got.Paused != 0 || got.PauseReason != "" || got.ObjectsDone != 0 ||
		got.VersionsKept != 0 || !got.StartedAt.Valid || got.FinishedAt.Valid {
		t.Errorf("a new pass: %+v", got)
	}
	start("decrypting", "encrypting") // 9b
	finish("encrypting", "on")
	refused(`UPDATE files_crypt SET state = 'encrypting'`, steps)
	refused(`UPDATE files_crypt SET state = 'off'`, steps)
	start("on", "decrypting")
	finish("decrypting", "on") // a restore
	start("on", "decrypting")
	finish("decrypting", "off")
	if got, _ := q.GetFilesCrypt(ctx); got.State != "off" || got.KeyID != "" || !got.FinishedAt.Valid {
		t.Errorf("towards off the key is forgotten: %+v", got)
	}
	if _, err := q.SetFilesCryptKey(ctx, store.SetFilesCryptKeyParams{KeyID: key, Now: 3}); err != nil {
		t.Fatal(err)
	}
	start("off", "encrypting")
	finish("encrypting", "off") // a restore to the local disk
	if s := state(); s != "off" {
		t.Errorf("state %s", s)
	}
	if err := q.SetFilesCryptRecoveryShown(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if got, _ := q.GetFilesCrypt(ctx); got.RecoveryShownAt.Int64 != 7 || got.UpdatedAt != 7 {
		t.Errorf("SetFilesCryptRecoveryShown: %+v", got)
	}

	// 5. The six lists, the problems and the in-flight rows.
	const page = 1000
	missing := func(pass int64) string {
		t.Helper()
		var got []string
		ns, err := q.FilesCryptMissingNodes(ctx, store.FilesCryptMissingNodesParams{PassID: pass, Limit: page})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range ns {
			got = append(got, fmt.Sprintf("n:%s %d %s", r.ObjectKey.String, r.Size, r.Sha256))
		}
		ts, err := q.FilesCryptMissingThumbnails(ctx, store.FilesCryptMissingThumbnailsParams{PassID: pass, Limit: page})
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range ts {
			got = append(got, "t:"+k)
		}
		es, err := q.FilesCryptMissingNodeEvents(ctx, store.FilesCryptMissingNodeEventsParams{PassID: pass, Limit: page})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range es {
			got = append(got, fmt.Sprintf("e:%s %d", r.ObjectKey.String, r.Size))
		}
		hs, err := q.FilesCryptMissingHistoryBlobs(ctx, store.FilesCryptMissingHistoryBlobsParams{PassID: pass, Limit: page})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range hs {
			got = append(got, fmt.Sprintf("h:%s %d %s", r.ObjectKey, r.Size, r.Sha256))
		}
		as, err := q.FilesCryptMissingAddonBlobs(ctx, store.FilesCryptMissingAddonBlobsParams{PassID: pass, Limit: page})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range as {
			got = append(got, fmt.Sprintf("a:%s %d %s", r.ObjectKey, r.Size, r.Sha256))
		}
		qs, err := q.FilesCryptMissingQueued(ctx, store.FilesCryptMissingQueuedParams{PassID: pass, Limit: page})
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range qs {
			got = append(got, "q:"+k)
		}
		return strings.Join(got, "\n")
	}
	all := strings.Join([]string{
		"n:" + k1 + " 100 " + sum("a"), "n:" + k2 + " 200 ", "n:" + k3 + " 300 ",
		"t:" + t1,
		"e:" + k1 + " 100", "e:" + e1 + " 50",
		"h:" + h1 + " 10 " + sum("b"), "h:" + h2 + " 20 ",
		"a:" + a1 + " 30 " + sum("c"),
		"q:" + u1, "q:" + p1,
	}, "\n")
	if got := missing(5); got != all {
		t.Errorf("missing keys:\n%s\nwant\n%s", got, all)
	}
	if strings.Contains(missing(5), "mthumbs/") {
		t.Error("a mounted space's thumbnail is listed")
	}
	if err := q.InsertFilesCryptKey(ctx, store.InsertFilesCryptKeyParams{PassID: 5, ObjectKey: k1, Size: 100}); err != nil {
		t.Fatal(err)
	}
	if n, err := q.InsertFilesCryptProblem(ctx, store.InsertFilesCryptProblemParams{PassID: 5, ObjectKey: t1, Kind: "missing", Now: 1}); err != nil || n != 1 {
		t.Fatalf("InsertFilesCryptProblem: %d, %v", n, err)
	}
	if n, err := q.InsertFilesCryptProblem(ctx, store.InsertFilesCryptProblemParams{PassID: 5, ObjectKey: t1, Kind: "damaged", Now: 2}); err != nil || n != 0 {
		t.Fatalf("a key listed twice: %d, %v", n, err)
	}
	for _, pr := range []struct{ key, kind string }{{h2, "damaged"}, {a1, "mismatch"}, {u1, "read_failed"}} {
		if _, err := q.InsertFilesCryptProblem(ctx, store.InsertFilesCryptProblemParams{PassID: 5, ObjectKey: pr.key, Kind: pr.kind, Now: 3}); err != nil {
			t.Fatal(err)
		}
	}
	got5 := missing(5)
	for _, gone := range []string{k1, t1, h2, a1, u1} {
		if strings.Contains(got5, gone) {
			t.Errorf("a key handled or listed as a problem in pass 5 is still missing: %s\n%s", gone, got5)
		}
	}
	if got := missing(6); got != all {
		t.Errorf("a later pass lists every key again:\n%s", got)
	}
	if ks, err := q.ListFilesCryptMissingProblems(ctx, store.ListFilesCryptMissingProblemsParams{PassID: 5, Limit: page}); err != nil || len(ks) != 1 || ks[0] != t1 {
		t.Errorf("ListFilesCryptMissingProblems = %v, %v; want only %s", ks, err, t1)
	}
	if n, err := q.CountFilesCryptBlocking(ctx, 5); err != nil || n != 2 {
		t.Errorf("CountFilesCryptBlocking = %d, %v; want 2", n, err)
	}
	if ann, err := q.FilesCryptKeyAnnounced(ctx, u1); err != nil || !ann {
		t.Errorf("FilesCryptKeyAnnounced(announced) = %v, %v", ann, err)
	}
	if ann, err := q.FilesCryptKeyAnnounced(ctx, k1); err != nil || ann {
		t.Errorf("FilesCryptKeyAnnounced(a node's key) = %v, %v", ann, err)
	}
	for range 4 {
		if err := q.AddFilesCryptProblem(ctx, 4); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := q.DeleteFilesCryptProblemsOfKinds(ctx, 5); err != nil || n != 2 {
		t.Errorf("DeleteFilesCryptProblemsOfKinds = %d, %v", n, err)
	}
	if err := q.DecFilesCryptProblems(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if n, err := q.DeleteFilesCryptProblem(ctx, store.DeleteFilesCryptProblemParams{PassID: 5, ObjectKey: t1}); err != nil || n != 1 {
		t.Errorf("DeleteFilesCryptProblem = %d, %v", n, err)
	}
	if err := q.DecFilesCryptProblems(ctx, 9); err != nil {
		t.Fatal(err)
	}
	if got, _ := q.GetFilesCrypt(ctx); got.ProblemsCount != 0 {
		t.Errorf("problems_count %d, want 0 (never below)", got.ProblemsCount)
	}
	if err := q.InsertFilesCryptInflight(ctx, store.InsertFilesCryptInflightParams{PassID: 5, ObjectKey: k2, OldVersion: "v1", TempVersion: "t1"}); err != nil {
		t.Fatal(err)
	}
	if rows, err := q.ListFilesCryptInflight(ctx); err != nil || len(rows) != 1 || rows[0].OldVersion != "v1" || rows[0].TempVersion != "t1" {
		t.Errorf("ListFilesCryptInflight = %+v, %v", rows, err)
	}
	if err := q.DeleteFilesCryptInflight(ctx, store.DeleteFilesCryptInflightParams{PassID: 5, ObjectKey: k2}); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertFilesCryptKey(ctx, store.InsertFilesCryptKeyParams{PassID: 7, ObjectKey: k2, Size: 1}); err != nil {
		t.Fatal(err)
	}
	if n, err := q.ClearFilesCryptKeysChunk(ctx, store.ClearFilesCryptKeysChunkParams{PassID: 7, Limit: 10}); err != nil || n != 1 {
		t.Errorf("ClearFilesCryptKeysChunk = %d, %v; want the row of pass 5 only", n, err)
	}
	if n, err := q.ClearFilesCryptProblemsChunk(ctx, store.ClearFilesCryptProblemsChunkParams{PassID: 7, Limit: 10}); err != nil || n != 1 {
		t.Errorf("ClearFilesCryptProblemsChunk = %d, %v", n, err)
	}
	if n := count(t, db, `SELECT count(*) FROM files_crypt_keys WHERE pass_id = 7`); n != 1 {
		t.Error("the current pass's keys were cleared")
	}

	// 6. Down, then up: the schema of 43, then the same schema of 44.
	if _, err := p.DownTo(ctx, 43); err != nil {
		t.Fatal(err)
	}
	if got := master(); !slices.Equal(got, schema43) {
		t.Errorf("down to 43:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(schema43, "\n"))
	}
	if _, err := p.UpTo(ctx, 44); err != nil {
		t.Fatal(err)
	}
	if got := master(); !slices.Equal(got, schema44) {
		t.Errorf("up to 44 again: the schema differs")
	}
}
