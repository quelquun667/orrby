package api

// POST /account/import (owner's decision, 2026-12-04): an archive of GET
// /account/export, already uploaded in the caller's personal space, brought
// back as a task of the queue (internal/tasks): its files/ into the
// personal space, its notes/, calendar.ics and reminders.ics to each
// addon's POST /import/<mode>, as the caller. "merge" doubles nothing;
// "replace" puts the whole personal space in the trash first, in one batch,
// the archive and its folders excepted, and asks a recent confirmation.
// The quick checks (the archive, the passphrase, the room) answer at once;
// the task's result is the summary (importReportJSON).

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/agecrypt"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/quota"
	"github.com/quelquun667/orrby/internal/tasks"
)

// importKindName is the kind of an import's task.
const importKindName = "account.import"

// Modes of an import.
const (
	importMerge   = "merge"
	importReplace = "replace"
)

// importNeedsConfirm reports whether an import in mode asks a recent
// confirmation (the password and the second factor): a replace, which puts
// the whole personal space in the trash. Pure.
func importNeedsConfirm(mode string) bool { return mode != importMerge }

// ageHeader starts every file age encrypts (age-encryption.org/v1).
const ageHeader = agecrypt.Magic

// openAge opens the age file r with passphrase (agecrypt.DecryptContext):
// errPassphraseWrong when the passphrase does not open it, import_invalid
// (encryption) when it is not encrypted with a passphrase or asks too much
// work. The key is derived under agecrypt's lock, one derivation at a time
// in the whole process (scrypt takes about 256 MiB for about a second), and
// the wait for that lock ends with ctx (a cancelled task, a request that
// went away). The rest of a decryption streams in little memory, so no
// other bound is needed here.
func openAge(ctx context.Context, r io.Reader, passphrase string) (io.Reader, error) {
	plain, err := agecrypt.DecryptContext(ctx, r, passphrase)
	switch {
	case errors.Is(err, agecrypt.ErrWrongPassphrase):
		return nil, errPassphraseWrong
	case errors.Is(err, agecrypt.ErrNotPassphrase), errors.Is(err, agecrypt.ErrWorkFactor), errors.Is(err, agecrypt.ErrNotAge):
		return nil, &importInvalid{Reason: "encryption"}
	}
	return plain, err
}

var (
	errImportRunning = &apiError{status: http.StatusConflict, code: "import_running",
		message: "An import of your data is already running. Wait until it ends, or cancel it."}
	errPassphraseRequired = &apiError{status: http.StatusUnprocessableEntity, code: "passphrase_required",
		message: "This archive is protected by a passphrase. Give it to import the archive."}
	errPassphraseWrong = &apiError{status: http.StatusUnprocessableEntity, code: "passphrase_wrong",
		message: "This passphrase does not open the archive."}
)

// importRequest is the body of POST /account/import.
type importRequest struct {
	Node       string `json:"node"`
	Mode       string `json:"mode"`
	Passphrase string `json:"passphrase"`
}

// importParams are the task's params: never the passphrase, held in memory
// under Key (importState) for the run.
type importParams struct {
	Mode      string `json:"mode"`
	Encrypted bool   `json:"encrypted,omitempty"`
	Key       string `json:"key,omitempty"`
}

// importStartedJSON answers 202.
type importStartedJSON struct {
	Task int64 `json:"task"`
}

// importErrorJSON is an error of the quick checks, with its numbers flat
// next to the code, as the addons' import_over_limit.
type importErrorJSON struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Reason  string `json:"reason,omitempty"`
	Need    *int64 `json:"need,omitempty"`
	Used    *int64 `json:"used,omitempty"`
	Limit   *int64 `json:"limit,omitempty"`
}

// importState holds the passphrases of the imports queued or running (in
// memory only: a restart forgets them, and the task fails with
// passphrase_needed), and the people whose POST /account/import is
// checking, so that one person starts one import at a time while other
// people never wait for them.
type importState struct {
	mu   sync.Mutex
	busy map[int64]bool
	pass map[string]heldPassphrase
}

type heldPassphrase struct {
	value string
	at    time.Time
	// task is the import's task, 0 until it is queued.
	task int64
}

// passphraseTTL drops a passphrase whose task never ran, past every other
// way (forgetEnded).
const passphraseTTL = 24 * time.Hour

// begin marks owner's POST /account/import as checking: false when one of
// theirs already is (409 import_running). The lock is the person's: the
// copy of the archive, the key's derivation and the index of the space run
// outside any lock other people wait on.
func (st *importState) begin(owner int64) (release func(), ok bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.busy[owner] {
		return nil, false
	}
	if st.busy == nil {
		st.busy = map[int64]bool{}
	}
	st.busy[owner] = true
	return func() {
		st.mu.Lock()
		defer st.mu.Unlock()
		delete(st.busy, owner)
	}, true
}

func (st *importState) hold(key, value string, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.pass == nil {
		st.pass = map[string]heldPassphrase{}
	}
	for k, p := range st.pass {
		if now.Sub(p.at) > passphraseTTL {
			delete(st.pass, k)
		}
	}
	st.pass[key] = heldPassphrase{value: value, at: now}
}

// bind ties the passphrase held under key to its task, once queued.
func (st *importState) bind(key string, task int64) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if p, ok := st.pass[key]; ok {
		p.task = task
		st.pass[key] = p
	}
}

// take returns and forgets the passphrase held under key.
func (st *importState) take(key string) (string, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	p, ok := st.pass[key]
	delete(st.pass, key)
	return p.value, ok
}

// held counts the passphrases held (for the tests).
func (st *importState) held() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.pass)
}

// forgetEnded forgets the passphrases whose task will not run: waiting
// reports false for it (cancelled while queued, gone with its account).
// The task's state is read outside the lock; a passphrase not yet tied to
// its task is kept (its request is still answering).
func (st *importState) forgetEnded(waiting func(task int64) bool) {
	st.mu.Lock()
	tied := map[string]int64{}
	for k, p := range st.pass {
		if p.task != 0 {
			tied[k] = p.task
		}
	}
	st.mu.Unlock()
	for k, id := range tied {
		if !waiting(id) {
			st.take(k)
		}
	}
}

// forgetEndedImports forgets the passphrases of the imports that will not
// run (importState.forgetEnded): called when a task is cancelled, when an
// account is deleted, and every hour with the purge of the tasks. The
// task's Run takes its passphrase as it starts, and its Cleanup forgets it
// when it ends without running; this is for the ways a task ends without
// either (a cancel while queued, a deleted account's tasks).
func (s *Server) forgetEndedImports(ctx context.Context) {
	s.imports.forgetEnded(func(id int64) bool {
		t, err := s.q.GetTask(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return false
		}
		return err != nil || t.State == tasks.StateQueued || t.State == tasks.StateRunning
	})
}

// accountImport: POST /account/import. Only an archive the caller owns, a
// live file of their personal space (404 otherwise, whatever else it is);
// replace asks a recent confirmation (403 confirm_required); one import at
// a time per person (409 import_running). The archive, its passphrase and
// the room are checked before the task is queued (422, 507), and nothing is
// written then. Exports turned off by an administrator do not stop it.
func (s *Server) accountImport(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	var req importRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Mode != importMerge && req.Mode != importReplace {
		writeValidation(w, "Choose merge or replace.", map[string]string{"mode": "invalid"})
		return
	}
	if importNeedsConfirm(req.Mode) && !s.recentlyConfirmed(w, r, sess) {
		return
	}
	ctx := r.Context()
	node, sp, err := s.importArchiveNode(ctx, s.q, sess.user, req.Node)
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	release, ok := s.imports.begin(sess.user.ID)
	if !ok {
		s.writeTxError(w, r, errImportRunning)
		return
	}
	defer release()
	active, err := s.q.ActiveTasksOfKind(ctx, store.ActiveTasksOfKindParams{OwnerID: sess.user.ID, Kind: importKindName})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if len(active) > 0 {
		s.writeTxError(w, r, errImportRunning)
		return
	}
	arc, err := s.openImportArchive(ctx, node, req.Passphrase, true)
	if err != nil {
		s.writeImportError(w, r, err)
		return
	}
	defer arc.close()
	// An encrypted archive is read whole by the task only: the same checks
	// then fail the task (import_invalid, import_over_quota, no_room)
	// before anything is written.
	if arc.zip != nil {
		plan, err := planImport(arc.zip, defaultImportLimits)
		if err != nil {
			s.writeImportError(w, r, err)
			return
		}
		if err := s.importRoom(ctx, sess.user, sp, req.Mode, plan); err != nil {
			s.writeImportError(w, r, err)
			return
		}
	}
	p := importParams{Mode: req.Mode, Encrypted: arc.encrypted}
	if arc.encrypted {
		p.Key = rand.Text()
		s.imports.hold(p.Key, req.Passphrase, s.now())
	}
	params, _ := json.Marshal(p) //nolint:errchkjson // plain struct
	// No ByToken: an API token never reaches /account (403
	// token_not_allowed, tokenRouteAllowed).
	t, err := s.tasks.Enqueue(ctx, tasks.Request{Owner: sess.user.ID, Kind: importKindName, InputNodeID: node.ID,
		Params: params})
	if err != nil {
		if p.Key != "" {
			s.imports.take(p.Key)
		}
		s.writeTaskError(w, r, err)
		return
	}
	if p.Key != "" {
		s.imports.bind(p.Key, t.ID)
	}
	writeJSON(w, http.StatusAccepted, importStartedJSON{Task: t.ID})
}

// importNoRoom: the files of an archive do not fit in the quota (quota
// true) or on the disk.
type importNoRoom struct {
	quota      bool
	need, used int64
	limit      *int64
}

func (e *importNoRoom) Error() string { return fmt.Sprintf("import: no room for %d bytes", e.need) }

// importRoom checks that the files of plan fit, before anything is
// written: in the quota (the trash counts in it) and on the disk, with the
// uploads' margin.
func (s *Server) importRoom(ctx context.Context, user store.User, sp store.Space, mode string, plan importPlan) error {
	idx, err := s.spaceIndex(ctx, s.q, sp.ID)
	if err != nil {
		return err
	}
	recording, err := s.q.SpaceRecordsHistory(ctx, sp.ID)
	if err != nil {
		return fmt.Errorf("read the history of space %d: %w", sp.ID, err)
	}
	need := importNeed(mode, plan, idx, recording != 0)
	st, err := quota.Load(ctx, s.q, quota.SubjectOfKey(quotaUserFor(sp, user.ID)))
	if err != nil {
		return err
	}
	if !st.Allows(st.Used, 0, need) {
		return &importNoRoom{quota: true, need: need, used: st.Used, limit: st.Limit}
	}
	if err := s.DiskRoom(need); err != nil {
		if errors.Is(err, ErrNoRoom) {
			return &importNoRoom{need: need}
		}
		return err
	}
	return nil
}

// writeImportError answers an error of the quick checks.
func (s *Server) writeImportError(w http.ResponseWriter, r *http.Request, err error) {
	var room *importNoRoom
	if errors.As(err, &room) {
		if room.quota {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]importErrorJSON{"error": {
				Code: "import_over_quota", Message: "The files of this archive do not fit in your storage quota.",
				Need: &room.need, Used: &room.used, Limit: room.limit}})
			return
		}
		writeJSON(w, http.StatusInsufficientStorage, map[string]importErrorJSON{"error": {
			Code: "no_room", Message: "The server's disk has no room for the files of this archive.", Need: &room.need}})
		return
	}
	var inv *importInvalid
	if errors.As(err, &inv) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]importErrorJSON{"error": {
			Code: "import_invalid", Message: "This file is not an archive of Orrby that can be imported.", Reason: inv.Reason}})
		return
	}
	s.writeTxError(w, r, err)
}

// importArchiveNode returns the archive id names for user: a live file of
// user's own personal space, and that space. Anything else is
// errNodeNotFound: a file of another account, of a team space, a folder.
func (s *Server) importArchiveNode(ctx context.Context, q *store.Queries, user store.User, id string) (store.Node, store.Space, error) {
	if id == "" {
		return store.Node{}, store.Space{}, errNodeNotFound
	}
	sp, err := q.GetPersonalSpace(ctx, sql.NullInt64{Int64: user.ID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) || err == nil && sp.DeletedAt.Valid {
		return store.Node{}, store.Space{}, errNodeNotFound
	}
	if err != nil {
		return store.Node{}, store.Space{}, err
	}
	na, err := accessNode(ctx, q, user, id)
	if err != nil {
		return store.Node{}, store.Space{}, err
	}
	if !importArchiveAllowed(na.Node, sp) {
		return store.Node{}, store.Space{}, errNodeNotFound
	}
	return na.Node, sp, nil
}

// importArchiveAllowed reports whether n may be imported from: a live file
// of the personal space sp. Pure.
func importArchiveAllowed(n store.Node, sp store.Space) bool {
	return n.SpaceID == sp.ID && !n.IsDir && !n.DeletedAt.Valid && n.ObjectKey.Valid
}

// importArchive is an archive opened for reading.
type importArchive struct {
	zip       *zip.Reader
	encrypted bool
	close     func()
}

// openImportArchive opens the archive n: as it is stored when the storage
// reads at any offset (local), else copied to a spool file; decrypted into
// a spool file when age encrypted it (errPassphraseRequired without a
// passphrase, errPassphraseWrong when it does not open it). With keyOnly,
// an encrypted archive is only opened with its passphrase (the key
// derived, nothing decrypted: zip is nil), so that POST /account/import
// answers in a second however large it is; the task decrypts it whole.
func (s *Server) openImportArchive(ctx context.Context, n store.Node, passphrase string, keyOnly bool) (importArchive, error) {
	rc, err := s.openBlob(ctx, n)
	if err != nil {
		return importArchive{}, err
	}
	head := make([]byte, len(ageHeader))
	k, err := io.ReadFull(rc, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		_ = rc.Close()
		return importArchive{}, err
	}
	if _, err := rc.Seek(0, io.SeekStart); err != nil {
		_ = rc.Close()
		return importArchive{}, err
	}
	if string(head[:k]) == ageHeader {
		defer func() { _ = rc.Close() }()
		if passphrase == "" {
			return importArchive{}, errPassphraseRequired
		}
		plain, err := openAge(ctx, ctxReader{ctx: ctx, r: rc}, passphrase)
		if err != nil {
			return importArchive{}, err
		}
		if keyOnly {
			return importArchive{encrypted: true, close: func() {}}, nil
		}
		// The plain archive is smaller than the encrypted one (age adds a
		// header and 16 bytes per 64 KiB).
		f, size, err := s.spoolImport(n.Size, func(w io.Writer) error {
			_, err := io.Copy(w, plain)
			return err
		})
		if err != nil {
			return importArchive{}, err
		}
		zr, err := openImportZip(f, size)
		if err != nil {
			_ = f.Close()
			return importArchive{}, err
		}
		return importArchive{zip: zr, encrypted: true, close: func() { _ = f.Close() }}, nil
	}
	if ra, ok := rc.(io.ReaderAt); ok {
		zr, err := openImportZip(ra, n.Size)
		if err != nil {
			_ = rc.Close()
			return importArchive{}, err
		}
		return importArchive{zip: zr, close: func() { _ = rc.Close() }}, nil
	}
	defer func() { _ = rc.Close() }()
	f, size, err := s.spoolImport(n.Size, func(w io.Writer) error {
		_, err := io.Copy(w, ctxReader{ctx: ctx, r: rc})
		return err
	})
	if err != nil {
		return importArchive{}, err
	}
	zr, err := openImportZip(f, size)
	if err != nil {
		_ = f.Close()
		return importArchive{}, err
	}
	return importArchive{zip: zr, close: func() { _ = f.Close() }}, nil
}

// spoolImport writes, with fill, at most limit bytes to a spool file of the
// data's disk (its room checked first, as the uploads' margin) and returns
// it, unnamed, with its size.
func (s *Server) spoolImport(limit int64, fill func(io.Writer) error) (*os.File, int64, error) {
	if err := s.DiskRoom(limit); err != nil {
		return nil, 0, err
	}
	f, err := s.SpoolFile()
	if err != nil {
		return nil, 0, err
	}
	lw := &limitedWriter{w: f, left: limit}
	if err := fill(lw); err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, limit - lw.left, nil
}

// limitedWriter fails past left bytes.
type limitedWriter struct {
	w    io.Writer
	left int64
}

func (l *limitedWriter) Write(b []byte) (int, error) {
	if int64(len(b)) > l.left {
		return 0, errEntryTooLong
	}
	n, err := l.w.Write(b)
	l.left -= int64(n)
	return n, err
}

// spaceIndex returns the live nodes of the space spaceID by their path
// ("a/b/c.txt"), at most defaultImportLimits.Entries of them.
func (s *Server) spaceIndex(ctx context.Context, q *store.Queries, spaceID int64) (map[string]store.Node, error) {
	idx := map[string]store.Node{}
	budget := int64(defaultImportLimits.Entries)
	type folder struct{ id, path string }
	queue := []folder{{}}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f := queue[0]
		queue = queue[1:]
		var (
			kids []store.Node
			err  error
		)
		if f.id == "" {
			kids, err = q.ListChildren(ctx, store.ListChildrenParams{SpaceID: spaceID})
		} else {
			kids, err = q.ZipChildren(ctx, store.ZipChildrenParams{SpaceID: spaceID, ParentID: nullID(f.id), Most: budget + 1})
		}
		if err != nil {
			return nil, fmt.Errorf("children of %q: %w", f.id, err)
		}
		if budget -= int64(len(kids)); budget < 0 {
			return nil, errExportTooLarge
		}
		for _, k := range kids {
			p := path.Join(f.path, k.Name)
			idx[p] = k
			if k.IsDir {
				queue = append(queue, folder{k.ID, p})
			}
		}
	}
	return idx, nil
}

// importNeed is the room the files of plan take in the quota and on the
// disk: all of them for a replace (the trash still counts). For a merge, a
// file at a path where a file is follows the rule of an upload that
// replaces it (creditOf): when the space's history records (recording),
// the old content becomes an old version, which counts in no quota, so the
// file counts only by what it grows; when it does not, the old file goes
// to the trash, which counts, so the file counts whole, unless it has the
// old one's size: most likely the same bytes, left as they are (a change
// of the same size is caught when it is written: partial, over_quota).
// Pure.
func importNeed(mode string, plan importPlan, idx map[string]store.Node, recording bool) int64 {
	var need int64
	for _, f := range plan.Files {
		size := int64(f.File.UncompressedSize64) //nolint:gosec // bounded by planImport
		if old, ok := idx[f.Path]; ok && mode == importMerge && !old.IsDir {
			switch {
			case recording:
				size = max(size-old.Size, 0)
			case size == old.Size:
				size = 0
			}
		}
		need += size
	}
	return need
}

// importTrashed returns, among the live nodes of idx, the ones a replace
// puts in the trash (all but keep: the archive and its folders), and the
// top ones among them (whose parent is kept, or the root), which the
// history records. Pure.
func importTrashed(idx map[string]store.Node, keep map[string]bool) (all []string, top []store.Node) {
	for _, n := range idx {
		if keep[n.ID] {
			continue
		}
		all = append(all, n.ID)
		if !n.ParentID.Valid || keep[n.ParentID.String] {
			top = append(top, n)
		}
	}
	return all, top
}

// ---- The task ----

// importReportJSON is an import's summary, the result of its task.
type importReportJSON struct {
	Mode string `json:"mode"`
	// Cancelled: a person cancelled the import on the way; what was
	// imported before stays. Interrupted: Orrby stopped (or was cut) on the
	// way, which is not a cancel; what was imported before stays, and the
	// task fails with import_interrupted when Orrby starts again. Unknown:
	// what was imported before the stop was not recorded (Orrby was cut, or
	// the task was retried), so the part done is not known.
	Cancelled   bool              `json:"cancelled"`
	Interrupted bool              `json:"interrupted"`
	Unknown     bool              `json:"unknown"`
	Files       importFilesJSON   `json:"files"`
	Addons      []importAddonJSON `json:"addons"`
}

// importFilesJSON is the files part of the summary. State: done, partial
// (stopped on the way: Reason over_quota, no_room, cancelled, interrupted,
// access_lost, failed), not_done (Reason cancelled, interrupted, failed). A file changed since the archive
// follows the rule of an upload that replaces it (importOutcome): Updated
// counts the ones that got a new version (the same file, the old content
// in the history), Replaced the ones whose old file went to the trash (the
// space's history does not record: a new file, without the old one's
// shares and links).
type importFilesJSON struct {
	State     string           `json:"state"`
	Reason    string           `json:"reason,omitempty"`
	Added     int              `json:"added"`
	Updated   int              `json:"updated"`
	Replaced  int              `json:"replaced"`
	Unchanged int              `json:"unchanged"`
	Folders   int              `json:"folders"`
	Trashed   int              `json:"trashed"`
	Skipped   []importSkipJSON `json:"skipped"`
	More      int              `json:"more"`
}

// importAddonJSON is one addon's part. State: imported, not_in_archive,
// not_added, error (Reason: addon_in_error, too_large, http_<status>,
// import_over_limit, import_invalid, import_too_large, import_running,
// failed; Error is the addon's error object as it answered), not_done
// (Reason cancelled, interrupted, access_lost or failed: why the import
// ended before it). The counts and lists are the addon's answer.
type importAddonJSON struct {
	ID         string            `json:"id"`
	State      string            `json:"state"`
	Reason     string            `json:"reason,omitempty"`
	Added      int               `json:"added"`
	Updated    int               `json:"updated"`
	Unchanged  int               `json:"unchanged"`
	Skipped    []json.RawMessage `json:"skipped"`
	Simplified []json.RawMessage `json:"simplified"`
	More       int               `json:"more"`
	Error      json.RawMessage   `json:"error,omitempty"`
	// Removed counts the calendars or lists a replace deleted, Failed lists
	// the ones of the archive that did not come back (1.9.0).
	Removed int                    `json:"removed,omitempty"`
	Failed  []importCollectionFail `json:"failed,omitempty"`
}

// importListMost bounds the entries listed in one part's Skipped.
const importListMost = 100

func (f *importFilesJSON) skip(name, reason string) {
	if len(f.Skipped) >= importListMost {
		f.More++
		return
	}
	f.Skipped = append(f.Skipped, importSkipJSON{Name: shortName(name), Reason: reason})
}

// importKind runs the imports (the queue's kind).
type importKind struct{ s *Server }

func (importKind) Kind() string { return importKindName }

// Cleanup forgets the passphrase of a task that will not run again.
func (k importKind) Cleanup(_ context.Context, t addon.Task) error {
	var p importParams
	if json.Unmarshal(t.Params, &p) == nil && p.Key != "" {
		k.s.imports.take(p.Key)
	}
	return nil
}

// Run imports. A start after a cut one, or a retry, does not import again:
// a replace would ask no confirmation, and a passphrase is gone with the
// restart (passphrase_needed, import_interrupted: start it again from My
// account).
func (k importKind) Run(ctx context.Context, t addon.Task, progress func(float64)) (addon.TaskResult, error) {
	s := k.s
	var p importParams
	if err := json.Unmarshal(t.Params, &p); err != nil || (p.Mode != importMerge && p.Mode != importReplace) {
		return addon.TaskResult{}, &addon.TaskError{Code: "invalid", Err: err}
	}
	if t.Attempt > 1 {
		s.recordSecondStart(ctx, t, p.Mode)
	}
	pass, held := "", false
	if p.Key != "" {
		pass, held = s.imports.take(p.Key)
	}
	if p.Encrypted && !held {
		return addon.TaskResult{}, &addon.TaskError{Code: "passphrase_needed", Err: errors.New("the passphrase is no longer held")}
	}
	if t.Attempt > 1 {
		return addon.TaskResult{}, &addon.TaskError{Code: "import_interrupted", Err: errors.New("an import never starts again by itself")}
	}
	user, err := s.q.GetUserByID(ctx, int64(t.Owner))
	if err := uploaderStillAllowed(user, err); err != nil {
		return addon.TaskResult{}, &addon.TaskError{Code: "unavailable", Err: err}
	}
	// A token never starts an import (403 token_not_allowed), but the run
	// reads the account again like any other read of a person by id.
	user = RequestPerson(ctx, user)
	ctx = ContextWithUser(ctx, user)
	bg := context.WithoutCancel(ctx)
	rep := importReportJSON{Mode: p.Mode, Files: importFilesJSON{State: "not_done", Skipped: []importSkipJSON{}}, Addons: []importAddonJSON{}}
	defer func() {
		body, _ := json.Marshal(rep) //nolint:errchkjson // plain struct
		if err := s.q.SetTaskResult(bg, store.SetTaskResultParams{Result: sql.NullString{String: string(body), Valid: true}, ID: t.ID}); err != nil {
			s.logger.ErrorContext(bg, "import: record the summary", slog.Int64("task", t.ID), slog.String("error", err.Error()))
		}
	}()
	node, sp, err := s.importArchiveNode(ctx, s.q, user, t.InputNodeID)
	if err != nil {
		return addon.TaskResult{}, &addon.TaskError{Code: "archive_gone", Err: err}
	}
	arc, err := s.openImportArchive(ctx, node, pass, false)
	if err != nil {
		return addon.TaskResult{}, importTaskError(err)
	}
	defer arc.close()
	plan, err := planImport(arc.zip, defaultImportLimits)
	if err != nil {
		return addon.TaskResult{}, importTaskError(err)
	}
	// Again, for an encrypted archive the request could not read: nothing
	// is written yet.
	if err := s.importRoom(ctx, user, sp, p.Mode, plan); err != nil {
		return addon.TaskResult{}, importTaskError(err)
	}
	for _, sk := range plan.Skipped {
		rep.Files.skip(sk.Name, sk.Reason)
	}
	err = s.importFiles(ctx, user, sp, node, plan, p.Mode, &rep.Files, func(f float64) { progress(0.9 * f) })
	s.wakePreviews()
	s.wakeHashes()
	s.storageMemo.forget(user.ID)
	// Every addon is in the summary, run or "not done" with the reason the
	// files part ended the import (the trash failed, a cancel, a stop, the
	// account lost its rights).
	halt := ""
	if err != nil {
		halt = importReasonFailed
	} else if rep.Files.Reason == importReasonAccessLost {
		halt = importReasonAccessLost
	}
	s.importAddons(ctx, plan, p.Mode, &rep, halt)
	switch {
	case ctx.Err() == nil:
	case tasks.CancelledByPerson(ctx):
		rep.Cancelled = true
	default:
		rep.Interrupted = true
	}
	if aerr := s.withTx(bg, func(q *store.Queries) error { return s.audit(bg, q, nil, importEvent(user, rep)) }); aerr != nil {
		s.logger.WarnContext(bg, "audit the import", slog.String("error", aerr.Error()))
	}
	if ctx.Err() != nil {
		return addon.TaskResult{}, ctx.Err()
	}
	if err != nil {
		return addon.TaskResult{}, &addon.TaskError{Code: "failed", Err: err}
	}
	return addon.TaskResult{}, nil
}

// recordSecondStart gives the task, started again after a cut or a retry
// (and so never run again), the summary it needs: the one an earlier start
// recorded stays (a clean stop wrote an accurate one); without any (Orrby
// was cut, or a retry cleared it), it says that the part already done is
// not known. Before the passphrase is looked for, so that both ways fail
// with a summary.
func (s *Server) recordSecondStart(ctx context.Context, t addon.Task, mode string) {
	bg := context.WithoutCancel(ctx)
	cur, err := s.q.GetTask(bg, t.ID)
	if err != nil || cur.Result.Valid {
		return
	}
	body, _ := json.Marshal(importReportJSON{Mode: mode, Interrupted: true, Unknown: true, //nolint:errchkjson // plain struct
		Files:  importFilesJSON{State: "not_done", Reason: importReasonInterrupted, Skipped: []importSkipJSON{}},
		Addons: []importAddonJSON{}})
	if err := s.q.SetTaskResult(bg, store.SetTaskResultParams{Result: sql.NullString{String: string(body), Valid: true}, ID: t.ID}); err != nil {
		s.logger.ErrorContext(bg, "import: record the summary of a second start", slog.Int64("task", t.ID), slog.String("error", err.Error()))
	}
}

// haltReason is why an import whose context ended stops: "cancelled" when a
// person cancelled it, "interrupted" when Orrby stopped.
func haltReason(ctx context.Context) string {
	if tasks.CancelledByPerson(ctx) {
		return importReasonCancelled
	}
	return importReasonInterrupted
}

// importAccessLost reports whether err is the refusal of finishAllowed
// (404: the account, or the folder, is gone; 403: the account is disabled or
// may no longer write there): every file after it would be copied for
// nothing. Pure.
func importAccessLost(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && (ae.status == http.StatusNotFound || ae.status == http.StatusForbidden)
}

// importTaskError is the task's error of a check that failed before
// anything was written: the code of the request's answer. Pure.
func importTaskError(err error) error {
	var (
		room *importNoRoom
		inv  *importInvalid
		ae   *apiError
	)
	switch {
	case errors.As(err, &room) && room.quota:
		return &addon.TaskError{Code: "import_over_quota", Err: err}
	case errors.As(err, &room):
		return &addon.TaskError{Code: "no_room", Err: err}
	case errors.As(err, &inv), errors.Is(err, errEntryTooLong):
		return &addon.TaskError{Code: "import_invalid", Err: err}
	case errors.As(err, &ae):
		return &addon.TaskError{Code: ae.code, Err: err}
	}
	return &addon.TaskError{Code: "failed", Err: err}
}

// importEvent is the line of the audit log of an import: who, the mode and
// the counts; never a name. Pure.
func importEvent(u store.User, rep importReportJSON) audit.Event {
	addons, items := 0, 0
	for _, a := range rep.Addons {
		if a.State == "imported" {
			addons++
			items += a.Added + a.Updated
		}
	}
	return audit.Event{Action: audit.AccountImport, Target: userTarget(u), Details: map[string]any{
		"mode": rep.Mode, "added": rep.Files.Added, "updated": rep.Files.Updated, "replaced": rep.Files.Replaced,
		"unchanged": rep.Files.Unchanged, "skipped": len(rep.Files.Skipped) + rep.Files.More, "trashed": rep.Files.Trashed,
		"addons": addons, "items": items, "cancelled": rep.Cancelled,
	}}
}

// errImportStop ends the files part on the way (over_quota, no_room): what
// was imported stays, the addons still run.
type errImportStop struct{ reason string }

func (e errImportStop) Error() string { return "import stopped: " + e.reason }

// importFiles brings files/ into the personal space sp: the trash first for
// a replace, then the folders, then the files (unchanged, a new version, or
// new). A file over the quota or the disk's room stops the part (partial);
// a cancel too. It returns an error only for a failure of the trash.
func (s *Server) importFiles(ctx context.Context, user store.User, sp store.Space, archive store.Node,
	plan importPlan, mode string, rep *importFilesJSON, progress func(float64),
) error {
	if mode == importReplace {
		n, err := s.importTrash(ctx, user, sp, archive)
		if err != nil {
			rep.Reason = importReasonFailed
			return err
		}
		rep.Trashed = n
	}
	idx, err := s.spaceIndex(ctx, s.q, sp.ID)
	if err != nil {
		rep.Reason = importReasonFailed
		if ctx.Err() != nil {
			rep.Reason = haltReason(ctx)
		}
		return nil
	}
	stop := func(reason string) error {
		rep.State, rep.Reason = "partial", reason
		return nil
	}
	folderID := map[string]string{".": ""}
	for _, dir := range plan.Folders {
		if ctx.Err() != nil {
			return stop(haltReason(ctx))
		}
		parent, ok := folderID[path.Dir(dir)]
		if !ok {
			continue // its parent was left out, and named
		}
		if n, ok := idx[dir]; ok {
			if n.IsDir {
				folderID[dir] = n.ID
			} else {
				rep.skip("files/"+dir+"/", importReasonTaken)
			}
			continue
		}
		var made store.Node
		err := s.withTxRetry(ctx, func(q *store.Queries) error {
			u, err := finishAllowed(ctx, q, user.ID, uploadTarget{SpaceID: sp.ID, ParentID: parent, Name: path.Base(dir)})
			if err != nil {
				return err
			}
			made, err = createNode(ctx, q, newNode{SpaceID: sp.ID, ParentID: parent, Name: path.Base(dir), IsDir: true,
				UserID: u.ID, Now: s.now()})
			return err
		})
		if err != nil {
			if ctx.Err() != nil {
				return stop(haltReason(ctx))
			}
			if importAccessLost(err) {
				return stop(importReasonAccessLost)
			}
			rep.skip("files/"+dir+"/", importReasonTaken)
			continue
		}
		folderID[dir] = made.ID
		rep.Folders++
	}
	for i, f := range plan.Files {
		progress(float64(i) / float64(len(plan.Files)))
		if ctx.Err() != nil {
			return stop(haltReason(ctx))
		}
		parent, ok := folderID[path.Dir(f.Path)]
		if !ok {
			continue // its folder was left out, and named
		}
		old, has := idx[f.Path]
		if has && old.IsDir {
			rep.skip(f.File.Name, importReasonTaken)
			continue
		}
		res, err := s.importOneFile(ctx, user, sp, parent, f, old, has)
		var st errImportStop
		switch {
		case ctx.Err() != nil:
			return stop(haltReason(ctx))
		case errors.As(err, &st):
			return stop(st.reason)
		case importAccessLost(err):
			return stop(importReasonAccessLost)
		case err != nil:
			s.logger.WarnContext(ctx, "import: a file", slog.String("error", err.Error()))
			rep.skip(f.File.Name, res)
		case res == "unchanged":
			rep.Unchanged++
		case res == "updated":
			rep.Updated++
		case res == "replaced":
			rep.Replaced++
		default:
			rep.Added++
		}
	}
	progress(1)
	rep.State = "done"
	return nil
}

// importTrash puts every live node of the personal space sp in the trash
// in one batch, but the archive and its folders, and returns how many.
func (s *Server) importTrash(ctx context.Context, user store.User, sp store.Space, archive store.Node) (int, error) {
	var count int
	err := s.withTxRetry(ctx, func(q *store.Queries) error {
		// The archive and its folders are read again here, in the
		// transaction that trashes: it may have been moved since the
		// task started (archive is the node as it was then).
		keep := map[string]bool{archive.ID: true}
		cur, err := q.GetNode(ctx, archive.ID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			cur = store.Node{} // gone: nothing to keep
		case err != nil:
			return fmt.Errorf("read the archive: %w", err)
		}
		for id := cur.ParentID; id.Valid; {
			keep[id.String] = true
			n, err := q.GetNode(ctx, id.String)
			if err != nil {
				return fmt.Errorf("folder of the archive: %w", err)
			}
			id = n.ParentID
		}
		idx, err := s.spaceIndex(ctx, q, sp.ID)
		if err != nil {
			return err
		}
		all, top := importTrashed(idx, keep)
		now := s.now()
		err = setDeletedAt(ctx, q, all, sql.NullInt64{Int64: now.Unix(), Valid: true},
			sql.NullString{String: uuid.NewString(), Valid: true})
		if err != nil {
			return err
		}
		for _, n := range top {
			if err := recordEvent(ctx, q, nodeEvent{Node: n, Type: "delete", UserID: user.ID, At: now}); err != nil {
				return err
			}
		}
		count = len(all)
		return nil
	})
	return count, err
}

// importOneFile writes one file of the archive in the folder parent: left
// as it is when old (has) holds the same bytes, a new version of old when
// it differs, a new file otherwise. Through the core's ways: the quota and
// the file type rules, the storage, the history. Returns "unchanged",
// "updated" or "added"; on an error, the reason to list it with.
func (s *Server) importOneFile(ctx context.Context, user store.User, sp store.Space, parent string,
	f importFile, old store.Node, has bool,
) (string, error) {
	size := int64(f.File.UncompressedSize64) //nolint:gosec // bounded by planImport
	if err := s.DiskRoom(size); err != nil {
		if errors.Is(err, ErrNoRoom) {
			return "", errImportStop{reason: "no_room"}
		}
		return importReasonFailed, err
	}
	tmp, sum, err := s.spoolEntry(ctx, f.File)
	if err != nil {
		return importReasonMethod, err
	}
	defer func() { _ = os.Remove(tmp) }()
	if has {
		same, err := s.sameContent(ctx, old, size, sum)
		if err != nil {
			return importReasonFailed, err
		}
		if same {
			return "unchanged", nil
		}
	}
	name := path.Base(f.Path)
	target := uploadTarget{SpaceID: sp.ID, ParentID: parent, Name: name, Mime: detectFileMime(tmp, name)}
	if has {
		target.ReplaceID = old.ID
	}
	made, err := s.importStore(ctx, user, target, tmp, size, sum)
	if err != nil {
		switch {
		case errors.Is(err, errQuotaExceeded):
			return "", errImportStop{reason: "over_quota"}
		case isFileTypeRefused(err):
			return importReasonType, err
		}
		return importReasonFailed, err
	}
	return importOutcome(has, old.ID, made.ID), nil
}

// importOutcome is what writing a file of the archive did, as an upload
// that replaces a file does it (finishNode): "added" where no file was;
// "updated" when the file kept its node (a new version, the old content in
// the history); "replaced" when it got a new node (the space's history
// does not record: the old file went to the trash, and its shares and
// links stayed with it). Pure.
func importOutcome(had bool, oldID, madeID string) string {
	switch {
	case !had:
		return "added"
	case madeID == oldID:
		return "updated"
	}
	return "replaced"
}

// isFileTypeRefused reports a refusal of a file type rule (checkFileTypeIn).
func isFileTypeRefused(err error) bool {
	return errors.Is(err, errFileTypeBlocked)
}

// sameContent reports whether old holds the bytes of size and digest sum:
// its digest when known, else its bytes hashed.
func (s *Server) sameContent(ctx context.Context, old store.Node, size int64, sum string) (bool, error) {
	if old.Size != size {
		return false, nil
	}
	if old.Sha256.Valid && old.Sha256.String != "" {
		return old.Sha256.String == sum, nil
	}
	rc, err := s.openBlob(ctx, old)
	if err != nil {
		return false, err
	}
	defer func() { _ = rc.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, ctxReader{ctx: ctx, r: rc}); err != nil {
		return false, err
	}
	return hex.EncodeToString(h.Sum(nil)) == sum, nil
}

// importSpoolPattern names the spool files of spoolEntry.
const importSpoolPattern = "import-*"

// cleanImportSpool deletes the spool files spoolEntry left when Orrby
// stopped in the middle of an import (they are deleted as soon as their
// file is stored otherwise). Called once at the start of the task worker,
// before any import runs: no file of a running import is there then.
func (s *Server) cleanImportSpool() {
	if s.uploadDir == "" {
		return
	}
	left, _ := filepath.Glob(filepath.Join(s.uploadDir, spoolDirName, importSpoolPattern))
	for _, p := range left {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.logger.Warn("import: delete a spool file left by a stop", "error", err.Error())
		}
	}
}

// spoolEntry writes the entry f to a named spool file of the data's disk,
// at most the bytes it declared, and returns its path and SHA-256. The
// name is the spool's own, never the entry's.
func (s *Server) spoolEntry(ctx context.Context, f *zip.File) (string, string, error) {
	if s.uploadDir == "" {
		return "", "", errors.New("no upload folder configured")
	}
	dir := filepath.Join(s.uploadDir, spoolDirName)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", "", err
	}
	out, err := os.CreateTemp(dir, importSpoolPattern)
	if err != nil {
		return "", "", err
	}
	name := out.Name()
	rc, err := f.Open()
	if err == nil {
		h := sha256.New()
		var n int64
		n, err = io.Copy(io.MultiWriter(out, h), io.LimitReader(ctxReader{ctx: ctx, r: rc}, int64(f.UncompressedSize64)+1)) //nolint:gosec // bounded
		_ = rc.Close()
		if err == nil && uint64(n) != f.UncompressedSize64 { //nolint:gosec // n >= 0
			err = errEntryTooLong
		}
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			return name, hex.EncodeToString(h.Sum(nil)), nil
		}
	} else {
		_ = out.Close()
	}
	_ = os.Remove(name)
	return "", "", err
}

// importStore stores the file at tmp (size bytes, digest sum) as target, as
// the finish of an upload does: the quota early, the object under an
// intent, then the node (new, or the new content of target.ReplaceID) in
// one transaction that checks the rights, the file type rules and the quota
// again.
func (s *Server) importStore(ctx context.Context, user store.User, target uploadTarget, tmp string, size int64, sum string) (store.Node, error) {
	if err := s.checkFileTypeIn(ctx, s.q, target.SpaceID, target.Name); err != nil {
		return store.Node{}, err
	}
	if err := s.quotaFitsEarly(ctx, user, target, size); err != nil {
		return store.Node{}, err
	}
	key := uuid.NewString()
	uploadID := "import-" + key
	if err := s.beginStoring(ctx, key, uploadID); err != nil {
		return store.Node{}, err
	}
	defer s.endStoring(key)
	n, err := s.transferFile(ctx, key, tmp, uploadID)
	if err == nil && n != size {
		err = fmt.Errorf("import: stored %d bytes, expected %d", n, size)
	}
	var node store.Node
	if err == nil {
		var dropped []string
		err = s.withTxRetry(ctx, func(q *store.Queries) error {
			u, err := finishAllowed(ctx, q, user.ID, target)
			if err != nil {
				return err
			}
			if err := s.checkFileTypeIn(ctx, q, target.SpaceID, target.Name); err != nil {
				return err
			}
			if node, dropped, err = s.finishNode(ctx, q, u, target, size, key, sum); err != nil {
				return err
			}
			if n, err := q.DeleteUploadIntent(ctx, key); err != nil {
				return fmt.Errorf("delete the upload intent: %w", err)
			} else if n != 1 {
				return errIntentGone
			}
			return nil
		})
		if err == nil {
			s.deleteQueuedBlobs(ctx, dropped)
			return node, nil
		}
	}
	s.abandonObject(context.WithoutCancel(ctx), key)
	return store.Node{}, err
}

// importAddons hands each addon its part of the archive (exportParts), as
// the caller, through the core's in-process transport to its handler, as
// the export takes it (fetchAddonExport). The confirmation of a replace was
// asked by POST /account/import before the task was queued; this call
// never goes through serveAddon, and nothing else can make it: the task
// runs only once (Run refuses a second start), with the mode of its params.
// An addon absent, stopped or in error, or a part past the addon's
// ceiling, is told in the summary; the others still run. With halt, none runs
// and each is "not done" with that reason.
func (s *Server) importAddons(ctx context.Context, plan importPlan, mode string, rep *importReportJSON, halt string) {
	for _, p := range exportParts {
		a := importAddonJSON{ID: p.ID, Skipped: []json.RawMessage{}, Simplified: []json.RawMessage{}}
		switch {
		case halt != "":
			a.State, a.Reason = "not_done", halt
		case ctx.Err() != nil:
			a.State, a.Reason = "not_done", haltReason(ctx)
		default:
			s.importAddon(ctx, plan, p, mode, &a)
		}
		rep.Addons = append(rep.Addons, a)
	}
}

// importAddon imports one addon's part.
func (s *Server) importAddon(ctx context.Context, plan importPlan, p exportPart, mode string, a *importAddonJSON) {
	var (
		entry   *zip.File
		limit   int64 = maxCalendarImport
		ctype         = "text/calendar"
		present bool
	)
	switch p.ID {
	case "notes":
		present, limit, ctype = len(plan.Notes) > 0, maxNotesImport, "application/zip"
	case "calendar":
		entry, present = plan.Calendar, plan.Calendar != nil
	case "reminders":
		entry, present = plan.Reminders, plan.Reminders != nil
	}
	if p.Collection != nil && plan.Manifest.Format >= 2 {
		present = len(plan.Calendars) > 0 || mode == importReplace
		if p.Collection.Reminders {
			present = len(plan.ReminderLists) > 0 || mode == importReplace
		}
	}
	if !present {
		a.State = "not_in_archive"
		return
	}
	fail := func(reason string) { a.State, a.Reason = "error", reason }
	var (
		h     http.Handler
		state = AddonAbsent
	)
	if s.addons != nil {
		h, state = s.addons.Route(p.ID)
	}
	// #78: a part for an addon closed to the importer is told as one for an
	// addon not added, in error or not; the other parts go on (R7). The
	// export keeps it (fetchAddonExport has no guard, on purpose: R6).
	if state != AddonAbsent {
		u, _ := RequestUser(ctx)
		ok, err := s.AddonAllowed(ctx, u.ID, p.ID)
		if err != nil {
			s.logger.WarnContext(ctx, "import: an addon's access rule", slog.String("addon", p.ID), slog.String("error", err.Error()))
			fail(importReasonFailed)
			return
		}
		if !ok {
			state = AddonAbsent
		}
	}
	switch {
	case state == AddonInError:
		fail("addon_in_error")
		return
	case state != AddonRunning || h == nil:
		a.State = "not_added"
		return
	}
	if p.Collection != nil && plan.Manifest.Format >= 2 {
		s.importCollections(ctx, h, plan, p, mode, a)
		return
	}
	declared := plan.NotesBytes
	if entry != nil {
		declared = entry.UncompressedSize64
	}
	if declared > uint64(limit) { //nolint:gosec // limit > 0
		fail("too_large")
		return
	}
	body, size, err := s.spoolImport(limit+(64<<20), func(w io.Writer) error {
		if entry != nil {
			rc, err := entry.Open()
			if err != nil {
				return err
			}
			defer func() { _ = rc.Close() }()
			_, err = io.Copy(w, io.LimitReader(ctxReader{ctx: ctx, r: rc}, int64(entry.UncompressedSize64)+1)) //nolint:gosec // bounded
			return err
		}
		return rezipNotes(ctx, w, plan.Notes)
	})
	if err != nil {
		s.logger.WarnContext(ctx, "import: an addon's part", slog.String("addon", p.ID), slog.String("error", err.Error()))
		fail(importReasonFailed)
		return
	}
	defer func() { _ = body.Close() }()
	prefix := "/api/v1/addons/" + p.ID
	asCaller := http.HandlerFunc(func(w http.ResponseWriter, in *http.Request) { h.ServeHTTP(w, in.WithContext(ctx)) })
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, prefix+"/import/"+mode, io.NewSectionReader(body, 0, size))
	if err != nil {
		fail(importReasonFailed)
		return
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", ctype)
	resp, err := addon.HandlerTransport(http.StripPrefix(prefix, asCaller)).RoundTrip(req)
	if err != nil {
		s.logger.WarnContext(ctx, "import: an addon's part", slog.String("addon", p.ID), slog.String("error", err.Error()))
		fail(importReasonFailed)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		fail(importReasonFailed)
		return
	}
	if resp.StatusCode != http.StatusOK {
		fail("http_" + strconv.Itoa(resp.StatusCode))
		var e struct {
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(answer, &e) == nil && len(e.Error) > 0 {
			a.Error = e.Error
			var code struct {
				Code string `json:"code"`
			}
			if json.Unmarshal(e.Error, &code) == nil && strings.HasPrefix(code.Code, "import_") {
				a.Reason = code.Code
			}
		}
		return
	}
	var got struct {
		Added      int               `json:"added"`
		Updated    int               `json:"updated"`
		Unchanged  int               `json:"unchanged"`
		Skipped    []json.RawMessage `json:"skipped"`
		Simplified []json.RawMessage `json:"simplified"`
		More       int               `json:"more"`
	}
	if err := json.Unmarshal(answer, &got); err != nil {
		fail("invalid")
		return
	}
	a.State, a.Added, a.Updated, a.Unchanged, a.More = "imported", got.Added, got.Updated, got.Unchanged, got.More
	if got.Skipped != nil {
		a.Skipped = got.Skipped
	}
	if got.Simplified != nil {
		a.Simplified = got.Simplified
	}
}

// rezipNotes writes the entries of notes/ as one zip, their names without
// notes/ (each checked as the export checks an addon's: exportEntryName),
// copied as they are compressed.
func rezipNotes(ctx context.Context, w io.Writer, notes []*zip.File) error {
	bw := bufio.NewWriter(w)
	zw := zip.NewWriter(bw)
	for _, f := range notes {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel := strings.TrimPrefix(f.Name, "notes/")
		if rel == "" {
			continue
		}
		if _, ok := exportEntryName("notes/", rel); !ok || (f.Method != zip.Store && f.Method != zip.Deflate) {
			continue
		}
		if strings.HasSuffix(rel, "/") {
			if _, err := zw.CreateHeader(&zip.FileHeader{Name: rel, Method: zip.Store, Modified: f.Modified}); err != nil {
				return err
			}
			continue
		}
		src, err := f.OpenRaw()
		if err != nil {
			return err
		}
		dst, err := zw.CreateRaw(&zip.FileHeader{Name: rel, Method: f.Method, CRC32: f.CRC32,
			CompressedSize64: f.CompressedSize64, UncompressedSize64: f.UncompressedSize64, Modified: f.Modified})
		if err != nil {
			return err
		}
		if _, err := io.Copy(dst, io.LimitReader(src, int64(f.CompressedSize64))); err != nil { //nolint:gosec // bounded by planImport
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return bw.Flush()
}
