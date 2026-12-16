package db

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
)

// smKey is an object key of the managed storage (a UUID, 36 characters).
func smKey(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

// Migration 42 (1.10.0): the move of the managed storage. It only adds: a
// database of 41 keeps every row and has no move afterwards. Its queries
// read the five tables that name an object, never a mounted space's
// thumbnail; its triggers keep one move open at a time and a closed move
// closed. Down removes all it added.
func TestStorageMoveMigration(t *testing.T) {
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
	if _, err := p.UpTo(ctx, 41); err != nil {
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
		`INSERT INTO node_events (node_id, space_id, type, object_key, size) VALUES ('n2', 1, 'update', '`+e1+`', 50), ('n2', 1, 'update', '`+e1+`', NULL)`,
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
	schema41 := master()
	before, cols := tableDump(t, db, nil)

	// 2. Up: the schema of 41 is kept line by line, every row too.
	if _, err := p.UpTo(ctx, 42); err != nil {
		t.Fatal(err)
	}
	schema42 := master()
	for _, line := range schema41 {
		if !slices.Contains(schema42, line) {
			t.Errorf("lost or changed through the migration: %s", line)
		}
	}
	after, _ := tableDump(t, db, cols)
	for table, rows := range before {
		if after[table] != rows {
			t.Errorf("table %s changed through the migration:\nbefore\n%s\nafter\n%s", table, rows, after[table])
		}
	}
	for _, table := range []string{"storage_move", "storage_move_keys", "storage_move_problems"} {
		if n := count(t, db, `SELECT count(*) FROM `+table); n != 0 {
			t.Errorf("%s after the migration: %d rows, want none", table, n)
		}
	}
	q := store.New(db)

	// 3. The totals: 3 nodes, 1 thumbnail (not the mounted one), 2 keys of
	// node_events, 2 history blobs, 1 addon blob; the bytes of the nodes,
	// the history and the addon blobs.
	tot, err := q.StorageMoveTotals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// k1 is in nodes and node_events: one object; e1 (50 bytes, only in
	// node_events) is copied, so its bytes count.
	if tot.Objects != 8 || tot.Bytes != 100+200+300+50+10+20+30 {
		t.Errorf("StorageMoveTotals = %+v, want 8 objects and 710 bytes", tot)
	}

	// 5. One move open at a time; a closed move stays closed; the CHECKs,
	// tried with no move open, answer with their own error.
	ins := func() (int64, error) {
		return q.InsertStorageMove(ctx, store.InsertStorageMoveParams{SourceKind: "s3", SourceJson: `{"bucket":"orrby-files"}`,
			TargetKind: "local", TargetJson: "{}", StartedBy: sql.NullInt64{Int64: 1, Valid: true}, StartedAt: 10, UpdatedAt: 10})
	}
	first, err := ins()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ins(); err == nil || !strings.Contains(err.Error(), "another move is open") {
		t.Errorf("second open move: %v, want the trigger's refusal", err)
	}
	if n, err := q.SetStorageMoveEnded(ctx, store.SetStorageMoveEndedParams{State: "cancelled", Now: sql.NullInt64{Int64: 11, Valid: true}, ID: first, FromState: "copying"}); err != nil || n != 1 {
		t.Fatalf("cancel the first move: %d, %v", n, err)
	}
	mustExec(t, db,
		`INSERT INTO storage_move (state, source_kind, target_kind, started_at, updated_at, ended_at) VALUES ('old_deleted', 'local', 's3', 1, 1, 2)`,
		`INSERT INTO storage_move (state, source_kind, target_kind, started_at, updated_at, ended_at) VALUES ('old_forgotten', 'local', 's3', 1, 1, 2)`,
	)
	for _, state := range []string{"cancelled", "old_deleted", "old_forgotten"} {
		_, err := db.ExecContext(ctx, `UPDATE storage_move SET state = 'copying' WHERE state = ?`, state)
		if err == nil || !strings.Contains(err.Error(), "a closed move stays closed") {
			t.Errorf("a %s move opened again: %v", state, err)
		}
	}
	mustExec(t, db, `UPDATE storage_move SET reminded_at = 3, updated_at = 4 WHERE state = 'old_deleted'`,
		`UPDATE storage_move SET state = 'cancelled' WHERE state = 'cancelled'`)
	for _, s := range []string{
		`INSERT INTO storage_move (state, source_kind, target_kind, started_at, updated_at) VALUES ('nope', 'local', 's3', 1, 1)`,
		`INSERT INTO storage_move (state, source_kind, target_kind, source_json, started_at, updated_at) VALUES ('copying', 'local', 's3', 'not json', 1, 1)`,
		`INSERT INTO storage_move (state, source_kind, target_kind, started_at, updated_at, problems_accepted) VALUES ('copying', 'local', 's3', 1, 1, -1)`,
		`INSERT INTO storage_move (state, source_kind, target_kind, started_at, updated_at) VALUES ('copying', 'ftp', 's3', 1, 1)`,
	} {
		_, err := db.ExecContext(ctx, s)
		if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
			t.Errorf("%s: %v, want a CHECK refusal", s, err)
		}
	}
	move, err := ins()
	if err != nil {
		t.Fatalf("a move after the first was cancelled: %v", err)
	}
	if open, err := q.GetOpenStorageMove(ctx); err != nil || open.ID != move || open.State != "copying" {
		t.Errorf("GetOpenStorageMove = %+v, %v", open, err)
	}
	if erased, err := q.StorageMoveErasedSources(ctx); err != nil || len(erased) != 1 || !erased[0].EndedAt.Valid {
		t.Errorf("StorageMoveErasedSources = %+v, %v; want the old_deleted row only", erased, err)
	}

	// 4. Each StorageMoveMissing* gives its keys once, never a mounted
	// thumbnail; a key listed as a problem leaves them all; once copied,
	// none gives anything. The first page is asked with the zero value of
	// After, for all of them.
	const page = 1000
	missing := func() map[string][]string {
		t.Helper()
		got := map[string][]string{}
		ns, err := q.StorageMoveMissingNodes(ctx, store.StorageMoveMissingNodesParams{MoveID: move, Limit: page})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range ns {
			got["nodes"] = append(got["nodes"], fmt.Sprintf("%s %d %s", r.ObjectKey.String, r.Size, r.Sha256))
		}
		if got["thumbnails"], err = q.StorageMoveMissingThumbnails(ctx, store.StorageMoveMissingThumbnailsParams{MoveID: move, Limit: page}); err != nil {
			t.Fatal(err)
		}
		es, err := q.StorageMoveMissingNodeEvents(ctx, store.StorageMoveMissingNodeEventsParams{MoveID: move, Limit: page})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range es {
			got["events"] = append(got["events"], fmt.Sprintf("%s %d", r.ObjectKey.String, r.Size))
		}
		hs, err := q.StorageMoveMissingHistoryBlobs(ctx, store.StorageMoveMissingHistoryBlobsParams{MoveID: move, Limit: page})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range hs {
			got["history"] = append(got["history"], fmt.Sprintf("%s %d %s", r.ObjectKey, r.Size, r.Sha256))
		}
		as, err := q.StorageMoveMissingAddonBlobs(ctx, store.StorageMoveMissingAddonBlobsParams{MoveID: move, Limit: page})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range as {
			got["addon"] = append(got["addon"], fmt.Sprintf("%s %d %s", r.ObjectKey, r.Size, r.Sha256))
		}
		if got["queued"], err = q.StorageMoveMissingQueued(ctx, store.StorageMoveMissingQueuedParams{MoveID: move, Limit: page}); err != nil {
			t.Fatal(err)
		}
		for k, v := range got {
			if len(v) == 0 {
				delete(got, k)
			}
		}
		return got
	}
	want := map[string][]string{
		"nodes":      {k1 + " 100 " + sum("a"), k2 + " 200 ", k3 + " 300 "},
		"thumbnails": {t1},
		"events":     {k1 + " 100", e1 + " 50"},
		"history":    {h1 + " 10 " + sum("b"), h2 + " 20 "},
		"addon":      {a1 + " 30 " + sum("c")},
		"queued":     {u1, p1},
	}
	if got := missing(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("missing keys:\n%v\nwant\n%v", got, want)
	}
	// A key whose events all have a NULL size comes with the size -1.
	kn := smKey(12)
	mustExec(t, db, `INSERT INTO node_events (node_id, space_id, type, object_key, size) VALUES ('n2', 1, 'update', '`+kn+`', NULL)`)
	nulls, err := q.StorageMoveMissingNodeEvents(ctx, store.StorageMoveMissingNodeEventsParams{MoveID: move, Limit: page})
	if err != nil {
		t.Fatal(err)
	}
	var seenNull bool
	for _, r := range nulls {
		if r.ObjectKey.String == kn {
			seenNull = true
			if r.Size != -1 {
				t.Errorf("event size of %s = %d, want -1", kn, r.Size)
			}
		}
	}
	if !seenNull {
		t.Errorf("the key %s with no known size is not listed: %+v", kn, nulls)
	}
	mustExec(t, db, `DELETE FROM node_events WHERE object_key = '`+kn+`'`)
	all := []string{k1, k2, k3, e1, h1, h2, a1, u1, p1, t1}
	for _, k := range all {
		if n, err := q.InsertStorageMoveProblem(ctx, store.InsertStorageMoveProblemParams{MoveID: move, ObjectKey: k, Kind: "source_missing", Now: 1}); err != nil || n != 1 {
			t.Fatalf("problem %s: %d, %v", k, n, err)
		}
	}
	if got := missing(); len(got) != 0 {
		t.Errorf("keys listed as problems still missing: %v", got)
	}
	if err := q.ClearStorageMoveProblems(ctx); err != nil {
		t.Fatal(err)
	}
	if got := missing(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("missing keys after ClearStorageMoveProblems:\n%v", got)
	}
	for i, k := range all {
		if err := q.InsertStorageMoveKey(ctx, store.InsertStorageMoveKeyParams{MoveID: move, ObjectKey: k, Size: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if got := missing(); len(got) != 0 {
		t.Errorf("keys copied still missing: %v", got)
	}
	if c, err := q.CountStorageMoveKeys(ctx, move); err != nil || c.Objects != int64(len(all)) {
		t.Errorf("CountStorageMoveKeys = %+v, %v", c, err)
	}

	// 6. A key copied whose node is gone is unnamed, unless it is queued
	// for delete.
	unnamed := func() []string {
		t.Helper()
		got, err := q.StorageMoveUnnamedKeys(ctx, store.StorageMoveUnnamedKeysParams{MoveID: move, Limit: page})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := unnamed(); len(got) != 0 {
		t.Errorf("unnamed keys before any delete: %v", got)
	}
	mustExec(t, db, `DELETE FROM nodes WHERE id = 'n3'`)
	if got := unnamed(); !slices.Equal(got, []string{k3}) {
		t.Errorf("unnamed keys = %v, want %s", got, k3)
	}
	mustExec(t, db, `INSERT INTO pending_blob_deletes (object_key, since) VALUES ('`+k3+`', 2)`)
	if got := unnamed(); len(got) != 0 {
		t.Errorf("a key queued for delete is unnamed: %v", got)
	}

	// 7. Every problem is kept, each once; the approval writes the count.
	for i := range 1200 {
		if n, err := q.InsertStorageMoveProblem(ctx, store.InsertStorageMoveProblemParams{MoveID: move, ObjectKey: smKey(1000 + i), Kind: "source_mismatch", Now: 1}); err != nil || n != 1 {
			t.Fatalf("problem %d: %d, %v", i, n, err)
		}
	}
	if n, err := q.InsertStorageMoveProblem(ctx, store.InsertStorageMoveProblemParams{MoveID: move, ObjectKey: smKey(1000), Kind: "source_missing", Now: 2}); err != nil || n != 0 {
		t.Errorf("a problem listed twice: %d, %v", n, err)
	}
	if n := count(t, db, `SELECT count(*) FROM storage_move_problems`); n != 1200 {
		t.Errorf("%d problems kept, want 1200", n)
	}
	if ps, err := q.ListStorageMoveProblems(ctx, store.ListStorageMoveProblemsParams{MoveID: move, Limit: 5}); err != nil || len(ps) != 5 || ps[0].NodeName != "" {
		t.Errorf("ListStorageMoveProblems = %+v, %v", ps, err)
	}
	// The name of what holds the key: a node, a thumbnail's node, a version's
	// node, an add-on; '' for a key nothing holds.
	for _, k := range []string{k1, t1, h1, h2, a1} {
		mustExec(t, db, `INSERT INTO storage_move_problems (move_id, object_key, kind, found_at) VALUES (`+fmt.Sprint(move)+`, '`+k+`', 'source_missing', 1)`)
	}
	named, err := q.ListStorageMoveProblems(ctx, store.ListStorageMoveProblemsParams{MoveID: move, Limit: 2000})
	if err != nil {
		t.Fatal(err)
	}
	holders := map[string]string{}
	for _, r := range named {
		holders[r.ObjectKey] = r.NodeName + "|" + r.ThumbOf + "|" + r.VersionOf + "|" + r.AddonID
	}
	for k, wantHolder := range map[string]string{k1: "a.txt|||", t1: "|a.txt||", h1: "||a.txt|", h2: "|||", a1: "|||notes"} {
		if holders[k] != wantHolder {
			t.Errorf("ListStorageMoveProblems holder of %s = %q, want %q", k, holders[k], wantHolder)
		}
	}
	mustExec(t, db, `DELETE FROM storage_move_problems WHERE object_key IN ('`+strings.Join([]string{k1, t1, h1, h2, a1}, "','")+`')`)
	for range 3 {
		if err := q.AddStorageMoveProblem(ctx, store.AddStorageMoveProblemParams{UpdatedAt: 3, ID: move}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := q.SetStorageMoveState(ctx, store.SetStorageMoveStateParams{State: "awaiting_approval", Now: 4, ID: move, FromState: "catching_up"}); err != nil || n != 0 {
		t.Errorf("a state changed from the wrong one: %d, %v", n, err)
	}
	if n, err := q.SetStorageMoveState(ctx, store.SetStorageMoveStateParams{State: "awaiting_approval", Now: 4, ID: move, FromState: "copying"}); err != nil || n != 1 {
		t.Fatalf("to awaiting_approval: %d, %v", n, err)
	}
	if n, err := q.AcceptStorageMoveProblems(ctx, store.AcceptStorageMoveProblemsParams{Now: 5, ID: move, Seen: 2}); err != nil || n != 0 {
		t.Errorf("an approval of a count no longer shown: %d, %v", n, err)
	}
	if n, err := q.AcceptStorageMoveProblems(ctx, store.AcceptStorageMoveProblemsParams{Now: 5, ID: move, Seen: 3}); err != nil || n != 1 {
		t.Errorf("the approval: %d, %v", n, err)
	}
	if m, err := q.GetLastStorageMove(ctx); err != nil || m.ID != move || m.ProblemsCount != 3 || m.ProblemsAccepted != 3 {
		t.Errorf("after the approval: %+v, %v", m, err)
	}
	if err := q.ClearStorageMoveKeys(ctx); err != nil {
		t.Fatal(err)
	}
	if err := q.ClearStorageMoveProblems(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT count(*) FROM storage_move_keys`) + count(t, db, `SELECT count(*) FROM storage_move_problems`); n != 0 {
		t.Errorf("%d rows left after the clears", n)
	}
	if n, err := q.ForgetOpenStorageMoves(ctx, store.ForgetOpenStorageMovesParams{EndedAt: sql.NullInt64{Int64: 6, Valid: true}, UpdatedAt: 6}); err != nil || n != 1 {
		t.Errorf("ForgetOpenStorageMoves = %d, %v; want the open move only", n, err)
	}

	// 8. Down, then up again: nothing else changes.
	if _, err := p.DownTo(ctx, 41); err != nil {
		t.Fatalf("down to 41: %v", err)
	}
	if got := master(); !slices.Equal(got, schema41) {
		t.Errorf("schema after down:\n%v\nwant\n%v", got, schema41)
	}
	if _, err := p.UpTo(ctx, 42); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if got := master(); !slices.Equal(got, schema42) {
		t.Errorf("schema after down and up:\n%v\nwant\n%v", got, schema42)
	}
	if n := count(t, db, `SELECT count(*) FROM storage_move`); n != 0 {
		t.Errorf("moves after down and up: %d", n)
	}
}
