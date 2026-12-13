package api

// The write paths of the storage move (1.10.0): every write that captured
// the storage takes the Holder's gate, the orphan sweep holds while a move
// has not switched, an upload over the target's largest object is refused
// during a move to S3, and the confirmation's history cap and reserved room.

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/history"
	"github.com/quelquun667/orrby/internal/storage"
)

// openMove inserts a storage move in state, from local to targetKind.
func openMove(t *testing.T, exec func(q string, args ...any), state, targetKind string) {
	t.Helper()
	exec(`INSERT INTO storage_move (state, source_kind, target_kind, started_at, updated_at) VALUES (?, 'local', ?, 1, 1)`,
		state, targetKind)
}

// dropMoveTables makes the move unreadable (a database error).
func dropMoveTables(exec func(q string, args ...any)) {
	for _, tbl := range []string{"storage_move_problems", "storage_move_keys", "storage_move"} {
		exec(`DROP TABLE ` + tbl)
	}
}

// holderOn returns a Holder over a new local storage, and the storage.
func holderOn(t *testing.T) (*storage.Holder, *storage.Local, string) {
	t.Helper()
	dir := t.TempDir()
	l, err := storage.NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	return storage.NewHolder(l, storage.Status{Kind: storage.KindLocal, State: storage.StateReady}), l, dir
}

func hasObject(t *testing.T, st storage.Storage, key string) bool {
	t.Helper()
	_, err := st.Stat(t.Context(), key)
	return err == nil
}

// gatedPut is a storage without Adopt whose Put waits for proceed, once it
// said it entered.
type gatedPut struct {
	storage.Storage
	entered chan struct{}
	proceed chan struct{}
}

func (g *gatedPut) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	close(g.entered)
	<-g.proceed
	return g.Storage.Put(ctx, key, r)
}

func dataFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestTransferWaitsForFreeze: a finish that comes during a freeze waits,
// then goes to the storage the switch set, not to the one that was current
// (W1, local Adopt); a freeze waits for a transfer already running, which
// counts as a write until its Put ends (W2, Put).
func TestTransferWaitsForFreeze(t *testing.T) {
	u := newUploadEnv(t)
	h, a, _ := holderOn(t)
	_, b, _ := holderOn(t)
	u.srv.storage = h

	thaw, err := h.Freeze(t.Context(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	key := uuid.NewString()
	done := make(chan error, 1)
	go func() {
		_, err := u.srv.transferFile(context.WithoutCancel(t.Context()), key, dataFile(t, "frozen"), "u1")
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("the transfer ended during the freeze (%v), want it to wait", err)
	default:
	}
	h.Set(b, storage.Status{Kind: storage.KindLocal, State: storage.StateReady})
	thaw()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !hasObject(t, b, key) || hasObject(t, a, key) {
		t.Errorf("after the switch: in the new storage %v, in the old %v; want only the new",
			hasObject(t, b, key), hasObject(t, a, key))
	}

	// A transfer running when the freeze comes: counted until its Put ends.
	g := &gatedPut{Storage: b, entered: make(chan struct{}), proceed: make(chan struct{})}
	h.Set(g, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	key2 := uuid.NewString()
	go func() {
		_, err := u.srv.transferFile(context.WithoutCancel(t.Context()), key2, dataFile(t, "running"), "u2")
		done <- err
	}()
	<-g.entered
	if n := h.Writing(); n != 1 {
		t.Errorf("Writing() = %d during the transfer's Put, want 1", n)
	}
	frozen := make(chan error, 1)
	go func() {
		thaw, err := h.Freeze(context.WithoutCancel(t.Context()), time.Minute)
		if err == nil {
			thaw()
		}
		frozen <- err
	}()
	close(g.proceed)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-frozen; err != nil {
		t.Fatalf("freeze after the transfer: %v", err)
	}
	if !hasObject(t, b, key2) {
		t.Error("the running transfer's object is missing")
	}
}

// TestAddonPutWaitsForFreeze: an addon object written during a freeze waits
// and goes to the storage the switch set; a Put already running holds the
// freeze until it ends, and the transaction after it is outside the gate.
func TestAddonPutWaitsForFreeze(t *testing.T) {
	d := newBlobEnv(t)
	h, a, _ := holderOn(t)
	_, b, _ := holderOn(t)
	d.srv.storage = h

	thaw, err := h.Freeze(t.Context(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- d.srv.AddonBlobPut(context.WithoutCancel(t.Context()), "devices", "frozen", d.alex.ID, strings.NewReader("hello"), 5)
	}()
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("the addon Put ended during the freeze (%v), want it to wait", err)
	default:
	}
	h.Set(b, storage.Status{Kind: storage.KindLocal, State: storage.StateReady})
	thaw()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var key string
	if err := d.db.QueryRowContext(t.Context(), `SELECT object_key FROM addon_blobs WHERE addon_id = 'devices' AND key = 'frozen'`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if !hasObject(t, b, key) || hasObject(t, a, key) {
		t.Errorf("after the switch: in the new storage %v, in the old %v; want only the new",
			hasObject(t, b, key), hasObject(t, a, key))
	}

	g := &gatedPut{Storage: b, entered: make(chan struct{}), proceed: make(chan struct{})}
	h.Set(g, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	go func() {
		done <- d.srv.AddonBlobPut(context.WithoutCancel(t.Context()), "devices", "running", d.alex.ID, strings.NewReader("hello"), 5)
	}()
	<-g.entered
	if n := h.Writing(); n != 1 {
		t.Errorf("Writing() = %d during the addon Put, want 1", n)
	}
	close(g.proceed)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := h.Writing(); n != 0 {
		t.Errorf("Writing() = %d after the addon Put, want 0", n)
	}
}

// TestSweepHeldDuringMove: while a storage move is open before switched,
// the sweep lists nothing, deletes nothing and leaves the marker's token
// alone, at start as in a tour; a move begun during the listing holds the
// tour before the marker; a database that cannot say holds too; after the
// switch, the sweep runs again.
func TestSweepHeldDuringMove(t *testing.T) {
	e := newSweepEnv(t)
	ctx := t.Context()
	old := orphanKey(1)
	e.put(old, 48*time.Hour)

	openMove(t, e.exec, "copying", "s3")
	e.srv.markStorageAtStart(ctx)
	if e.exists(sweepMarkerKey) {
		t.Error("the storage was marked at the start during a move")
	}
	st := e.srv.sweepOrphans(ctx)
	if !strings.Contains(st.Held, "storage move") || st.Seen != 0 || st.Deleted != 0 {
		t.Errorf("tour during a move: held %q, seen %d, deleted %d; want held for the storage move, nothing listed",
			st.Held, st.Seen, st.Deleted)
	}
	if j := e.srv.lastSweepJSON(); j == nil || !strings.Contains(j.Held, "storage move") {
		t.Errorf("administration page: %+v, want held for the storage move", j)
	}
	e.wantKept(old)
	if tok, _ := e.srv.sweepSetting(ctx, sweepTokenSetting); tok != "" {
		t.Errorf("the sweep token changed during a move: %q", tok)
	}

	// Switched: the sweep runs again.
	e.exec(`UPDATE storage_move SET state = 'switched', switched_at = 2`)
	if st := e.srv.sweepOrphans(ctx); st.Held != "" || st.Deleted != 1 {
		t.Errorf("tour after the switch: held %q, deleted %d; want 1 deleted", st.Held, st.Deleted)
	}
	e.wantGone(old)
	tok, _ := e.srv.sweepSetting(ctx, sweepTokenSetting)

	// A move begun while the tour lists: held before the marker rolls.
	e.exec(`UPDATE storage_move SET state = 'old_forgotten', ended_at = 3`)
	old2 := orphanKey(2)
	e.put(old2, 48*time.Hour)
	e.st.end = func() error {
		openMove(t, e.exec, "copying", "local")
		return nil
	}
	if st := e.srv.sweepOrphans(ctx); !strings.Contains(st.Held, "storage move") || st.Deleted != 0 {
		t.Errorf("move begun during the listing: held %q, deleted %d", st.Held, st.Deleted)
	}
	e.st.end = nil
	e.wantKept(old2)
	if now, _ := e.srv.sweepSetting(ctx, sweepTokenSetting); now != tok {
		t.Errorf("the sweep token rolled although a move began: %q, was %q", now, tok)
	}

	// A move begun and switched while the tour lists (CVF1100, F2): held
	// before the marker rolls, the token and the orphan kept.
	e.exec(`UPDATE storage_move SET state = 'old_forgotten', ended_at = 4`)
	e.st.end = func() error {
		openMove(t, e.exec, "switched", "local")
		return nil
	}
	if st := e.srv.sweepOrphans(ctx); !strings.Contains(st.Held, "storage move began during the sweep") || st.Deleted != 0 {
		t.Errorf("move switched during the listing: held %q, deleted %d", st.Held, st.Deleted)
	}
	e.st.end = nil
	e.wantKept(old2)
	if now, _ := e.srv.sweepSetting(ctx, sweepTokenSetting); now != tok {
		t.Errorf("the sweep token rolled although a move switched during the listing: %q, was %q", now, tok)
	}

	// The move cannot be read: held.
	dropMoveTables(e.exec)
	// The administration page tells the reason: the move could not be read.
	if st := e.srv.sweepOrphans(ctx); !strings.Contains(st.Held, "storage move could not be read") || st.Deleted != 0 {
		t.Errorf("unreadable move: held %q, deleted %d; want held as unreadable", st.Held, st.Deleted)
	}
	e.wantKept(old2)
}

// TestSweepMarkerWaitsForFreeze: the marker the sweep writes takes the
// gate (W9): during a freeze it waits, and it goes to the store the tour
// listed.
func TestSweepMarkerWaitsForFreeze(t *testing.T) {
	e := newSweepEnv(t)
	h := storage.NewHolder(e.st, storage.Status{Kind: storage.KindLocal, State: storage.StateReady})
	e.srv.storage = h
	thaw, err := h.Freeze(t.Context(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.srv.rollSweepMarker(context.WithoutCancel(t.Context()), e.st)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("the marker was written during the freeze (%v), want it to wait", err)
	default:
	}
	thaw()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !e.exists(sweepMarkerKey) {
		t.Error("no marker after the thaw")
	}
}

// TestMaxObjectDuringMoveToS3: on a local storage, which has no largest
// object, an upload over S3's is refused at its creation while a move to
// S3 has not switched; not for a move to a local disk, nor after the
// switch, nor for a size S3 takes.
func TestMaxObjectDuringMoveToS3(t *testing.T) {
	u := newUploadEnv(t)
	ctx := t.Context()
	over := int(storage.S3MaxObjectSize + 1)
	tooLarge := func() bool {
		rec := u.create(u.alexC, over, u.alexMeta("big.bin"))
		return rec.Code == http.StatusRequestEntityTooLarge && strings.Contains(rec.Body.String(), `"too_large"`)
	}
	if tooLarge() {
		t.Fatal("no move: an upload over S3's largest object is refused as too large by a local storage")
	}
	openMove(t, u.exec, "copying", "local")
	if tooLarge() || u.srv.objectTooLarge(ctx, int64(over)) {
		t.Error("move to a local disk: refused as too large")
	}
	u.exec(`UPDATE storage_move SET state = 'cancelled', ended_at = 2`)
	openMove(t, u.exec, "catching_up", "s3")
	if !tooLarge() {
		t.Error("move to S3 before the switch: an upload over S3's largest object is not refused")
	}
	if u.srv.objectTooLarge(ctx, storage.S3MaxObjectSize) {
		t.Error("move to S3: S3's largest object itself is refused")
	}
	u.exec(`UPDATE storage_move SET state = 'switched', switched_at = 3 WHERE state = 'catching_up'`)
	if u.srv.objectTooLarge(ctx, int64(over)) {
		t.Error("after the switch (to a local storage in this test): refused as too large")
	}
	dropMoveTables(u.exec)
	if !u.srv.objectTooLarge(ctx, int64(over)) {
		t.Error("move unreadable: an object over S3's largest is not refused")
	}
}

// TestHistoryCapFor: the default cap of the old versions a storage kind
// gives: 10% of the data's disk for the local disk, 50 GB on S3; the purge
// reads it for the current storage.
func TestHistoryCapFor(t *testing.T) {
	f := newFilesEnv(t)
	ctx := t.Context()
	const total = 2_000_000_000_000 // a 2 TB disk: 200 GB, not S3's 50
	f.srv.diskStats = func(string) (uint64, uint64, error) { return total, total / 2, nil }
	local := history.DefaultUnquotedMax(false, total)
	if local != 200_000_000_000 {
		t.Fatalf("setup: 10%% of 2 TB = %d", local)
	}
	if got := f.srv.historyCapFor(ctx, storage.KindLocal); got != local {
		t.Errorf("historyCapFor(local) = %d, want %d (10%% of %d)", got, local, total)
	}
	if got := f.srv.historyCapFor(ctx, storage.KindS3); got != history.DefaultS3UnquotedMaxBytes {
		t.Errorf("historyCapFor(s3) = %d, want %d", got, history.DefaultS3UnquotedMaxBytes)
	}
	if got := f.srv.historyDefaultCap(ctx); got != local {
		t.Errorf("historyDefaultCap on a local storage = %d, want %d", got, local)
	}
	cur, _ := f.srv.blobs.Current()
	f.srv.blobs.Set(cur, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	if got := f.srv.historyDefaultCap(ctx); got != history.DefaultS3UnquotedMaxBytes {
		t.Errorf("historyDefaultCap on S3 = %d, want %d", got, history.DefaultS3UnquotedMaxBytes)
	}
	// A disk that cannot be measured: S3's cap.
	f.srv.diskStats = func(string) (uint64, uint64, error) { return 0, 0, os.ErrPermission }
	if got := f.srv.historyCapFor(ctx, storage.KindLocal); got != history.DefaultS3UnquotedMaxBytes {
		t.Errorf("historyCapFor(local), disk not measured = %d, want %d", got, history.DefaultS3UnquotedMaxBytes)
	}
}

// TestReservedBytes: the room a local target of a move must keep for the
// writes in progress: unfinished uploads, derived files, addon objects and
// copies, local or not.
func TestReservedBytes(t *testing.T) {
	u := newUploadEnv(t)
	if n := u.srv.uploads.reservedBytes(); n != 0 {
		t.Fatalf("nothing in progress: %d reserved", n)
	}
	u.mustCreate(u.alexC, 1000, u.alexMeta("a.bin"))
	u.srv.uploads.mu.Lock()
	u.srv.uploads.addonPuts = map[string]addonPut{"k": {owner: 1, size: 30}}
	u.srv.uploads.copies = map[string]*copyHold{"c1": {bytes: 200, local: true}, "c2": {bytes: 4000}}
	u.srv.uploads.mu.Unlock()
	if n := u.srv.uploads.reservedBytes(); n != 1000+30+200+4000 {
		t.Errorf("reservedBytes() = %d, want %d", n, 1000+30+200+4000)
	}
}

// currentStorageCallers is the output of
//
//	git grep -n "currentStorage()" -- '*.go' ':!*_test.go'
//
// on the 1.10.0 write paths, without the line numbers: each one reads (Open,
// Stat, a type assertion, a listing, a backup's source) or hands the
// storage to a function that takes the gate itself (rollSweepMarker) or
// runs before any move can begin (settleRestoreLedgerS3, at the start and
// at the end of the setup). A write takes the gate (beginWrite).
var currentStorageCallers = []string{
	"internal/api/addon_blobs.go:	obj, err := s.currentStorage().Open(ctx, b.ObjectKey)",
	"internal/api/addon_blobs.go:	obj, err := s.currentStorage().Open(ctx, b.ObjectKey)",
	"internal/api/addon_blobs.go:	obj, err := s.currentStorage().Open(ctx, objectKey)",
	"internal/api/backup_run.go:	src := serverbackup.Source{DatabaseCopy: copyPath, SecretKey: key, Storage: s.currentStorage(),",
	"internal/api/files_copy_run.go:		return r.s.currentStorage().Open(ctx, cur.ObjectKey.String)",
	"internal/api/files_copy_run.go:	_, adopter := s.currentStorage().(storage.Adopter)",
	"internal/api/orphans.go:	managed := s.currentStorage()",
	"internal/api/orphans.go:	st := s.currentStorage()",
	"internal/api/setup.go:		s.settleRestoreLedgerS3(r.Context(), s.currentStorage(), cur, ok, namedBy(s.q))",
	"internal/api/setup_restore.go:			s.settleRestoreLedgerS3(context.Background(), s.currentStorage(), cur, ok, namedBy(s.q))",
	"internal/api/upload.go:	if u, ok := s.currentStorage().(storage.Unavailable); ok {",
	"internal/api/upload.go:	if m, ok := s.currentStorage().(maxObjectSizer); ok && size > m.MaxObjectSize() {",
	"internal/api/upload.go:func (s *Server) currentStorage() storage.Storage {",
	"internal/api/upload.go:	a, ok := s.currentStorage().(staleAborter)",
}

// TestCurrentStorageReadOnly: the callers of currentStorage are the frozen
// list above, none writes on the line, and no variable it fills is written
// to in the rest of its function (Put, Adopt, Delete, Copy, or Adopt
// through a type assertion). A new caller fails until it is checked and
// added: a write that skips the gate is a file lost at the switch.
func TestCurrentStorageReadOnly(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	write := regexp.MustCompile(`\.(Put|Adopt|Delete|Copy)\(`)
	assigned := regexp.MustCompile(`^\s*(\w+)\s*:?=\s*\S*currentStorage\(\)\s*$`)
	var got []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		lines := readLines(t, name)
		for i, line := range lines {
			if !strings.Contains(line, "currentStorage()") {
				continue
			}
			got = append(got, "internal/api/"+name+":"+line)
			if write.MatchString(line) {
				t.Errorf("%s:%d writes on the line of currentStorage: %s", name, i+1, line)
			}
			m := assigned.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			v := regexp.QuoteMeta(m[1])
			uses := regexp.MustCompile(`\b` + v + `\.(Put|Adopt|Delete|Copy)\(|\b` + v + `\.\(storage\.(Adopter|Copier)\)`)
			for j := i + 1; j < len(lines) && lines[j] != "}"; j++ {
				if uses.MatchString(lines[j]) {
					t.Errorf("%s:%d writes to %s, filled by currentStorage at line %d: %s", name, j+1, m[1], i+1, lines[j])
				}
			}
		}
	}
	want := slices.Clone(currentStorageCallers)
	slices.Sort(got)
	slices.Sort(want)
	for _, l := range got {
		if i := slices.Index(want, l); i >= 0 {
			want = slices.Delete(want, i, i+1)
		} else {
			t.Errorf("new caller of currentStorage, check that it only reads (a write takes beginWrite), then add it: %s", l)
		}
	}
	for _, l := range want {
		t.Errorf("caller of currentStorage gone, remove it from the list: %s", l)
	}
}

func readLines(t *testing.T, name string) []string {
	t.Helper()
	f, err := os.Open(name) //nolint:gosec // a source file of this package
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // read only
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}
