package filecryptmove

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

var (
	// errStopped: the round stopped on a pause.
	errStopped = errors.New("filecryptmove: stopped")
	// errCut: a test cut the object at a step, as a crash would.
	errCut = errors.New("filecryptmove: cut by a test")
	// errPromoteChanged: the temporary changed before its promotion (412).
	errPromoteChanged = errors.New("filecryptmove: the temporary changed before its promotion")
)

// entry is a key of the inventory, with the sum the database knows ("" none).
type entry struct{ key, sum string }

// outcome is what became of one object.
type outcome int

const (
	outSkip   outcome = iota // nothing noted: gone, announced without its object, or abandoned
	outNoted                 // noted done, or as a problem
	outLater                 // left for a later round (the pass yielded to a backup)
	outPaused                // the pass paused (key_locked, service_down)
)

// cut is the tests' crash point; false in the server.
func (e *Engine) cut(step, key string) bool { return e.at != nil && e.at(step, key) }

type lister func(ctx context.Context, q *store.Queries, pass int64, after string) ([]entry, error)

func sumText(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case []byte:
		return string(s)
	}
	return ""
}

// lists are the six inventories of the 1.10.0 move; those that know the
// sum first, so that a key in several is handled once per round, with it.
func (e *Engine) lists() []lister {
	lot := e.t.PassLot
	return []lister{
		func(ctx context.Context, q *store.Queries, pass int64, after string) ([]entry, error) {
			rows, err := q.FilesCryptMissingNodes(ctx, store.FilesCryptMissingNodesParams{After: after, PassID: pass, Limit: lot})
			out := make([]entry, len(rows))
			for i, r := range rows {
				out[i] = entry{r.ObjectKey.String, r.Sha256}
			}
			return out, err
		},
		func(ctx context.Context, q *store.Queries, pass int64, after string) ([]entry, error) {
			rows, err := q.FilesCryptMissingHistoryBlobs(ctx, store.FilesCryptMissingHistoryBlobsParams{After: after, PassID: pass, Limit: lot})
			out := make([]entry, len(rows))
			for i, r := range rows {
				out[i] = entry{r.ObjectKey, sumText(r.Sha256)}
			}
			return out, err
		},
		func(ctx context.Context, q *store.Queries, pass int64, after string) ([]entry, error) {
			rows, err := q.FilesCryptMissingAddonBlobs(ctx, store.FilesCryptMissingAddonBlobsParams{After: after, PassID: pass, Limit: lot})
			out := make([]entry, len(rows))
			for i, r := range rows {
				out[i] = entry{r.ObjectKey, r.Sha256}
			}
			return out, err
		},
		func(ctx context.Context, q *store.Queries, pass int64, after string) ([]entry, error) {
			rows, err := q.FilesCryptMissingThumbnails(ctx, store.FilesCryptMissingThumbnailsParams{After: after, PassID: pass, Limit: lot})
			out := make([]entry, len(rows))
			for i, k := range rows {
				out[i] = entry{key: k}
			}
			return out, err
		},
		func(ctx context.Context, q *store.Queries, pass int64, after string) ([]entry, error) {
			rows, err := q.FilesCryptMissingNodeEvents(ctx, store.FilesCryptMissingNodeEventsParams{After: after, PassID: pass, Limit: lot})
			out := make([]entry, len(rows))
			for i, r := range rows {
				out[i] = entry{key: r.ObjectKey.String}
			}
			return out, err
		},
		func(ctx context.Context, q *store.Queries, pass int64, after string) ([]entry, error) {
			rows, err := q.FilesCryptMissingQueued(ctx, store.FilesCryptMissingQueuedParams{Limit: lot, After: after, PassID: pass})
			out := make([]entry, len(rows))
			for i, k := range rows {
				out[i] = entry{key: k}
			}
			return out, err
		},
	}
}

// progress counts the pass's work and writes it every ProgressEvery.
type progress struct {
	e                      *Engine
	mu                     sync.Mutex
	done, bytes, rem, kept int64
	last                   time.Time
}

func (e *Engine) progressOf(row store.FilesCrypt) *progress {
	return &progress{e: e, done: row.ObjectsDone, bytes: row.BytesDone, rem: row.VersionsRemoved, kept: row.VersionsKept}
}

func (p *progress) add(ctx context.Context, done, size, rem, kept int64) {
	p.mu.Lock()
	p.done, p.bytes, p.rem, p.kept = p.done+done, p.bytes+max(size, 0), p.rem+rem, p.kept+kept
	p.mu.Unlock()
	p.flush(ctx, false)
}

func (p *progress) flush(ctx context.Context, force bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.e.h.Now()
	if !force && now.Sub(p.last) < p.e.t.ProgressEvery {
		return
	}
	p.last = now
	if err := p.e.h.Queries().SetFilesCryptProgress(ctx, store.SetFilesCryptProgressParams{
		ObjectsDone: p.done, BytesDone: p.bytes, VersionsRemoved: p.rem, VersionsKept: p.kept, Now: now.Unix(),
	}); err != nil && ctx.Err() == nil {
		p.e.log().Warn("files encryption: write the progress", "err", err)
	}
}

// yieldToBackup waits while a server backup runs (the pass cedes).
func (e *Engine) yieldToBackup(ctx context.Context) error {
	for e.h.BackupRunning() {
		if err := e.sleep(ctx, e.t.BackupPoll); err != nil {
			return err
		}
	}
	return nil
}

// round lists the keys the pass has not handled, page by page, and handles
// them PassWorkers at a time, in the server's heavy-task slot. It returns
// how many it noted or left for later (0: nothing new). Stopped by a pause,
// it returns errStopped at once: the objects in progress are abandoned,
// their temporaries removed (Resume waits for them).
func (e *Engine) round(ctx context.Context, raw storage.RawObjects) (int, error) {
	release, err := e.h.HeavySlot(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	q := e.h.Queries()
	row, err := q.GetFilesCrypt(ctx)
	if err != nil {
		return 0, err
	}
	e.refreshTotals(ctx, q, row)
	// The bucket's guards, once a pass (again after a resume or a boot):
	// whether a replaced version is removed (VersionAction).
	guards := e.guardsOf(ctx, raw, row.PassID)
	rctx, cancel := context.WithCancel(ctx)
	e.mu.Lock()
	e.cancel = cancel
	e.mu.Unlock()
	defer cancel()
	pr := e.progressOf(row)
	sem := make(chan struct{}, max(e.t.PassWorkers, 1))
	var handled atomic.Int64
	seen := map[string]bool{}
	stopped := func() bool { return e.stop.Load() || rctx.Err() != nil }
lists:
	for _, list := range e.lists() {
		after := ""
		for {
			page, err := list(rctx, q, row.PassID, after)
			if err != nil {
				if stopped() {
					break lists
				}
				return 0, err
			}
			for _, en := range page {
				after = en.key
				if en.key == "" || seen[en.key] {
					continue
				}
				seen[en.key] = true
				if stopped() || e.yieldToBackup(rctx) != nil {
					break lists
				}
				select {
				case sem <- struct{}{}:
				case <-rctx.Done():
					break lists
				}
				e.objs.add()
				go func(en entry) {
					defer e.objs.done()
					defer func() { <-sem }()
					switch e.object(rctx, raw, guards, row, pr, en) {
					case outNoted, outLater:
						handled.Add(1)
					case outPaused:
						e.stop.Store(true)
					}
				}(en)
			}
			if int64(len(page)) < e.t.PassLot {
				break
			}
		}
	}
	if stopped() {
		return 0, errStopped
	}
	for range cap(sem) {
		sem <- struct{}{}
	}
	pr.flush(ctx, true)
	if e.stop.Load() || ctx.Err() != nil {
		return 0, errStopped
	}
	return int(handled.Load()), nil
}

// refreshTotals counts the inventory again at the start of a round: files
// written since the pass began (while it was paused, or between two rounds)
// are in it, and the pass handles them, so the total follows. It never goes
// under what is done, whatever was deleted since.
func (e *Engine) refreshTotals(ctx context.Context, q *store.Queries, row store.FilesCrypt) {
	tot, err := q.StorageMoveTotals(ctx)
	if err == nil {
		err = q.SetFilesCryptTotals(ctx, store.SetFilesCryptTotalsParams{
			ObjectsTotal: max(tot.Objects, row.ObjectsDone), BytesTotal: max(tot.Bytes, row.BytesDone)})
	}
	if err != nil && ctx.Err() == nil {
		e.log().Warn("files encryption: count the objects again", "err", err)
	}
}

// object handles one key: a changed object once more, a service error
// after Backoff, then the probe decides (B-B4).
func (e *Engine) object(ctx context.Context, raw storage.RawObjects, guards storage.BucketGuards, row store.FilesCrypt, pr *progress, en entry) outcome {
	changed, fails := 0, 0
	for {
		out, err := e.handle(ctx, raw, guards, row, pr, en)
		switch {
		case err == nil:
			return out
		case errors.Is(err, errCut):
			e.stop.Store(true)
			e.cancelRound()
			return outSkip
		case ctx.Err() != nil:
			return outSkip // abandoned by a pause
		case errors.Is(err, errPromoteChanged):
			changed++
			if changed < 2 { // once more, then mismatch
				continue
			}
			return e.problem(ctx, row, en.key, filecrypt.ProblemMismatch)
		case errors.Is(err, storage.ErrObjectChanged):
			changed++
			if changed < 2 { // once more, then read_failed
				continue
			}
			return e.problem(ctx, row, en.key, filecrypt.ProblemReadFailed)
		case errors.Is(err, filecrypt.ErrDamaged):
			return e.problem(ctx, row, en.key, filecrypt.ProblemDamaged)
		}
		if fails < len(e.t.Backoff) {
			if e.sleep(ctx, e.t.Backoff[fails]) != nil {
				return outSkip
			}
			fails++
			continue
		}
		if perr := raw.Probe(ctx); perr == nil {
			// The bucket answers: the failure is this object's (a policy
			// that denies one key, an archived object).
			e.log().Warn("files encryption: an object could not be read", "key", en.key, "err", err)
			return e.problem(ctx, row, en.key, filecrypt.ProblemReadFailed)
		}
		e.log().Warn("files encryption: the bucket does not answer", "err", err)
		e.autoPause(context.WithoutCancel(ctx), filecrypt.PauseServiceDown)
		return outPaused
	}
}

// window reads the first FirstWindow bytes of an object (all of a shorter
// one) through the bucket; rest reads the remainder.
func (e *Engine) window(ctx context.Context, obj storage.RawObject) (first []byte, rest io.Reader, err error) {
	rest = &limited{ctx: ctx, r: obj.Body, b: e.bucket}
	first = make([]byte, filecrypt.FirstWindow)
	n, err := io.ReadFull(rest, first)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		err = nil
	}
	return first[:n], rest, err
}

// seqFetch serves a filecrypt.Reader from a stream already open after
// first: the pass reads in order, one request per object.
func seqFetch(first []byte, rest io.Reader) filecrypt.Fetch {
	used := false
	return func(_ context.Context, off int64) (io.ReadCloser, error) {
		if used || off != int64(len(first)) {
			return nil, fmt.Errorf("%w: not read in order", filecrypt.ErrDamaged)
		}
		used = true
		return io.NopCloser(rest), nil
	}
}

// sums reads the rest of an object: the SHA-256 of its raw bytes and, for
// one of ours, of its plain text ("" when it does not decrypt: the raw sum
// goes on).
func (e *Engine) sums(ctx context.Context, first []byte, rest io.Reader, size int64, kind filecrypt.Kind, ring *filecrypt.Keyring) (rawSum, plainSum string, err error) {
	rh := sha256.New()
	rh.Write(first)
	tee := io.TeeReader(rest, rh)
	if kind.Class == filecrypt.Ours {
		r, oerr := filecrypt.Open(ctx, first, size, seqFetch(first, tee), ring)
		if oerr == nil {
			ph := sha256.New()
			_, oerr = io.Copy(ph, r)
			if oerr == nil {
				plainSum = hex.EncodeToString(ph.Sum(nil))
			}
		}
		if oerr != nil && !errors.Is(oerr, filecrypt.ErrDamaged) {
			return "", "", oerr
		}
	}
	if _, err := io.Copy(io.Discard, tee); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(rh.Sum(nil)), plainSum, nil
}

// handle is steps 1 to 7 for one key.
func (e *Engine) handle(ctx context.Context, raw storage.RawObjects, guards storage.BucketGuards, row store.FilesCrypt, pr *progress, en entry) (outcome, error) {
	st := filecrypt.State(row.State)
	ring := e.h.Crypt().Ring()
	cur := ""
	if ring != nil {
		cur, _ = ring.Current()
	}
	if e.cut("get", en.key) {
		return outSkip, errCut
	}
	// 1. The object as stored.
	obj, err := raw.GetRaw(ctx, en.key)
	if errors.Is(err, storage.ErrNotFound) {
		return e.absent(ctx, row, en.key)
	}
	if err != nil {
		return outSkip, err
	}
	body := obj.Body
	defer func() { _ = body.Close() }()
	first, rest, err := e.window(ctx, obj)
	if err != nil {
		return outSkip, err
	}
	// 2. Its class, and the table.
	kind := filecrypt.Classify(first, obj.Size, ring)
	act, pk := filecrypt.PassDecision(st, kind, cur)
	if act == filecrypt.ActPauseKeyLocked {
		e.autoPause(context.WithoutCancel(ctx), filecrypt.PauseKeyLocked)
		return outPaused, nil
	}
	asPlain := kind.Class == filecrypt.Plain
	// 2b. A person's file that looks like one of ours (A-M5): the raw
	// bytes against the sum the database knows.
	if kind.Class != filecrypt.Plain && en.sum != "" {
		rawSum, plainSum, err := e.sums(ctx, first, rest, obj.Size, kind, ring)
		if err != nil {
			return outSkip, err
		}
		switch {
		case rawSum == en.sum:
			act, pk, asPlain = filecrypt.ActDone, filecrypt.ProblemNone, true
			if st == filecrypt.StateEncrypting {
				act = filecrypt.ActRewrite // sealed as it is
			}
		case kind.Class == filecrypt.Ours && plainSum == en.sum:
			// The table.
		case kind.Class == filecrypt.Ours:
			act, pk = filecrypt.ActProblem, filecrypt.ProblemForeignHeader
		}
		if act == filecrypt.ActRewrite {
			again, err := raw.GetRaw(ctx, en.key)
			if errors.Is(err, storage.ErrNotFound) {
				return e.absent(ctx, row, en.key)
			}
			if err != nil {
				return outSkip, err
			}
			_ = body.Close()
			body = again.Body
			if again.ETag != obj.ETag || again.VersionID != obj.VersionID || again.Size != obj.Size {
				return outSkip, storage.ErrObjectChanged
			}
			if first, rest, err = e.window(ctx, again); err != nil {
				return outSkip, err
			}
		}
	}
	if act == filecrypt.ActProblem {
		return e.problem(ctx, row, en.key, pk), nil
	}
	plainSize := obj.Size
	if !asPlain {
		if plainSize, err = filecrypt.PlainSize(obj.Size); err != nil {
			return outSkip, filecrypt.ErrDamaged
		}
	}
	if act == filecrypt.ActDone {
		e.noteDone(ctx, row, pr, en.key, plainSize)
		return outNoted, nil
	}
	return e.rewrite(ctx, raw, guards, row, pr, en, obj.VersionID, first, rest, asPlain, plainSize, ring)
}

// rewrite is steps 3 to 7: the temporary, its reading back, the promotion.
func (e *Engine) rewrite(ctx context.Context, raw storage.RawObjects, guards storage.BucketGuards, row store.FilesCrypt, pr *progress, en entry,
	oldVer string, first []byte, rest io.Reader, asPlain bool, plainSize int64, ring *filecrypt.Keyring) (outcome, error) {
	st := filecrypt.State(row.State)
	// 3. The plain text, its sum on the way, in the target form.
	var plain io.Reader
	if asPlain {
		plain = io.MultiReader(bytes.NewReader(first), rest)
	} else {
		r, err := filecrypt.Open(ctx, first, filecrypt.EncSize(plainSize), seqFetch(first, rest), ring)
		if err != nil {
			return outSkip, err
		}
		plain = r
	}
	srcHash := sha256.New()
	up := io.TeeReader(plain, srcHash)
	upSize := plainSize
	if st == filecrypt.StateEncrypting {
		s, err := filecrypt.NewSealer(ring)
		if err != nil {
			return outSkip, err
		}
		up, upSize = s.Reader(up), filecrypt.EncSize(plainSize)
	}
	if e.cut("put", en.key) {
		return outSkip, errCut
	}
	tempVer, err := raw.PutTemp(ctx, en.key, up, upSize)
	if err != nil {
		e.dropTemp(ctx, raw, guards, en.key, tempVer)
		return outSkip, err
	}
	srcSum := hex.EncodeToString(srcHash.Sum(nil))
	if e.cut("verify", en.key) {
		return outSkip, errCut
	}
	tempSum, tempTag, err := e.readTemp(ctx, raw, en.key, st, ring)
	if err != nil {
		e.dropTemp(ctx, raw, guards, en.key, tempVer)
		if errors.Is(err, filecrypt.ErrDamaged) || errors.Is(err, filecrypt.ErrNotOurs) {
			return e.problem(ctx, row, en.key, filecrypt.ProblemMismatch), nil
		}
		return outSkip, err
	}
	if tempSum != srcSum || (en.sum != "" && srcSum != en.sum) {
		e.dropTemp(ctx, raw, guards, en.key, tempVer)
		e.log().Warn("files encryption: the rewritten object does not match; the original stays", "key", en.key)
		return e.problem(ctx, row, en.key, filecrypt.ProblemMismatch), nil
	}
	// 4. Still named, no backup running: the promotion, noted first.
	if e.cut("gone", en.key) {
		return outSkip, errCut
	}
	if e.gone(ctx, en.key) {
		e.dropTemp(ctx, raw, guards, en.key, tempVer)
		return outSkip, nil
	}
	if e.h.BackupRunning() {
		e.dropTemp(ctx, raw, guards, en.key, tempVer)
		return outLater, nil
	}
	keep := context.WithoutCancel(ctx) // past this point an object is finished, not abandoned
	if err := e.h.Queries().InsertFilesCryptInflight(keep, store.InsertFilesCryptInflightParams{
		PassID: row.PassID, ObjectKey: en.key, OldVersion: oldVer, TempVersion: tempVer,
	}); err != nil {
		e.dropTemp(ctx, raw, guards, en.key, tempVer)
		return outSkip, err
	}
	if e.cut("promote", en.key) {
		return outSkip, errCut
	}
	size, err := raw.PromoteTemp(keep, en.key, tempTag)
	if err != nil {
		if errors.Is(err, storage.ErrObjectChanged) {
			e.dropTemp(keep, raw, guards, en.key, tempVer)
			_ = e.h.Queries().DeleteFilesCryptInflight(keep, store.DeleteFilesCryptInflightParams{PassID: row.PassID, ObjectKey: en.key})
			return outSkip, errPromoteChanged
		}
		return outSkip, err // the line stays: the cleanup finishes it
	}
	// 5. Removed during the copy: the object just made goes too.
	if e.cut("after", en.key) {
		return outSkip, errCut
	}
	gone := e.gone(keep, en.key)
	if gone {
		if err := e.h.Holder().Delete(keep, en.key); err != nil {
			e.log().Warn("files encryption: remove an object deleted during its rewriting", "key", en.key, "err", err)
		}
	}
	// 6. The temporary, the version replaced, the line.
	if e.cut("versions", en.key) {
		return outSkip, errCut
	}
	if err := e.finishLine(keep, raw, guards, pr, row.PassID, en.key, oldVer, tempVer); err != nil {
		return outSkip, err
	}
	if size != upSize {
		return e.problem(keep, row, en.key, filecrypt.ProblemMismatch), nil
	}
	if gone {
		return outSkip, nil
	}
	// 7. Done.
	if e.cut("note", en.key) {
		return outSkip, errCut
	}
	e.noteDone(keep, row, pr, en.key, plainSize)
	return outNoted, nil
}

// readTemp reads the temporary back whole: its plain text's SHA-256
// (decrypted in encrypting), and the ETag of what was read, which pins
// the promotion.
func (e *Engine) readTemp(ctx context.Context, raw storage.RawObjects, key string, st filecrypt.State, ring *filecrypt.Keyring) (sum, etag string, err error) {
	rc, size, etag, err := raw.OpenTemp(ctx, key)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = rc.Close() }()
	h := sha256.New()
	var r io.Reader = &limited{ctx: ctx, r: rc, b: e.bucket}
	if st == filecrypt.StateEncrypting {
		first := make([]byte, filecrypt.FirstWindow)
		n, err := io.ReadFull(r, first)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return "", "", err
		}
		first = first[:n]
		if r, err = filecrypt.Open(ctx, first, size, seqFetch(first, r), ring); err != nil {
			return "", "", err
		}
	}
	if _, err := io.Copy(h, r); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(h.Sum(nil)), etag, nil
}

// dropTemp removes a temporary, even when ctx ended (an abandon).
func (e *Engine) dropTemp(ctx context.Context, raw storage.RawObjects, guards storage.BucketGuards, key, ver string) {
	if err := e.removeTemp(context.WithoutCancel(ctx), raw, guards, key, ver); err != nil {
		e.log().Warn("files encryption: remove a temporary", "key", key, "err", err)
	}
}

// guardsOf reads the bucket's guards once a pass (their probe writes and
// deletes an object): again for a new pass, and after a resume or a boot
// (forgetGuards), when the bucket may have changed.
func (e *Engine) guardsOf(ctx context.Context, raw storage.RawObjects, pass int64) storage.BucketGuards {
	e.mu.Lock()
	if e.guardsSet && e.guardsPass == pass {
		g := e.guards
		e.mu.Unlock()
		return g
	}
	e.mu.Unlock()
	g := raw.BucketGuards(ctx)
	if ctx.Err() != nil {
		return g // cut short: not kept
	}
	e.mu.Lock()
	e.guards, e.guardsPass, e.guardsSet = g, pass, true
	e.mu.Unlock()
	return g
}

// forgetGuards makes the next guardsOf read the bucket again.
func (e *Engine) forgetGuards() {
	e.mu.Lock()
	e.guardsSet = false
	e.mu.Unlock()
}

// versionsGo: the guards let a version be deleted for good.
func versionsGo(g storage.BucketGuards) bool {
	return g.CanDeleteVersions &&
		(g.Versioning == filecrypt.VersioningEnabled || g.Versioning == filecrypt.VersioningSuspended)
}

// removeTemp removes the temporary of key: its version ver when the guards
// let a version go. Else (no right to delete a version, a versioning
// unknown) the delete names no version and leaves a delete marker: a
// DELETE with a versionId asks s3:DeleteObjectVersion, the very right whose
// absence the guards saw, and would fail every time. A version refused
// anyway (the rights changed) falls back to the same. ErrNotFound is
// success.
func (e *Engine) removeTemp(ctx context.Context, raw storage.RawObjects, guards storage.BucketGuards, key, ver string) error {
	if !versionsGo(guards) {
		ver = ""
	}
	err := raw.DeleteTemp(ctx, key, ver)
	if err == nil || errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if ver == "" {
		return err
	}
	e.log().Warn("files encryption: a version of a temporary is kept", "key", key, "err", err)
	if err := raw.DeleteTemp(ctx, key, ""); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	return nil
}

// finishLine is step 6: the temporary removed, the version the promotion
// replaced removed when the bucket's guards let it (VersionAction; a
// refusal counts it kept), then the line of files_crypt_inflight. A
// replaced version the guards keep (no right to delete it, a versioning
// unknown) counts kept too; oldVer "" or "null" counts nothing.
func (e *Engine) finishLine(ctx context.Context, raw storage.RawObjects, guards storage.BucketGuards, pr *progress, pass int64, key, oldVer, tempVer string) error {
	if err := e.removeTemp(ctx, raw, guards, key, tempVer); err != nil {
		return err
	}
	switch {
	case filecrypt.VersionAction(guards.Versioning, oldVer, guards.CanDeleteVersions):
		if err := raw.DeleteVersion(ctx, key, oldVer); err != nil {
			e.log().Warn("files encryption: a replaced version is kept", "key", key, "err", err)
			pr.add(ctx, 0, 0, 0, 1)
		} else {
			pr.add(ctx, 0, 0, 1, 0)
		}
	case oldVer != "" && oldVer != "null":
		pr.add(ctx, 0, 0, 0, 1)
	}
	return e.h.Queries().DeleteFilesCryptInflight(ctx, store.DeleteFilesCryptInflightParams{PassID: pass, ObjectKey: key})
}

// gone: nothing names the key any more, nor announces it (V4 point 7). A
// failed read is not gone.
func (e *Engine) gone(ctx context.Context, key string) bool {
	refs, err := e.h.Queries().BlobKeyRefs(ctx, sql.NullString{String: key, Valid: true})
	if err != nil {
		return false
	}
	return refs.InUse == 0 && refs.Queued == 0
}

// absent: the object is not in the bucket. Gone, or only announced (an
// upload or a copy to come, B-B1): nothing is noted. Else missing.
func (e *Engine) absent(ctx context.Context, row store.FilesCrypt, key string) (outcome, error) {
	still, err := e.stillMissing(ctx, key)
	if err != nil || !still {
		return outSkip, err
	}
	return e.problem(ctx, row, key, filecrypt.ProblemMissing), nil
}

// stillMissing: an absent key is missing unless it is gone, or only
// announced (an upload intent or a pending delete, V4 point 4).
func (e *Engine) stillMissing(ctx context.Context, key string) (bool, error) {
	if e.gone(ctx, key) {
		return false, nil
	}
	announced, err := e.h.Queries().FilesCryptKeyAnnounced(ctx, key)
	if err != nil {
		return false, err
	}
	return !announced, nil
}

// noteDone is step 7.
func (e *Engine) noteDone(ctx context.Context, row store.FilesCrypt, pr *progress, key string, size int64) {
	if err := e.h.Queries().InsertFilesCryptKey(ctx, store.InsertFilesCryptKeyParams{PassID: row.PassID, ObjectKey: key, Size: size}); err != nil {
		e.log().Warn("files encryption: note an object done", "key", key, "err", err)
		return
	}
	pr.add(ctx, 1, size, 0, 0)
}

// problem notes a problem of the pass once.
func (e *Engine) problem(ctx context.Context, row store.FilesCrypt, key string, kind filecrypt.ProblemKind) outcome {
	now := e.now()
	ctx = context.WithoutCancel(ctx)
	err := e.h.InTx(ctx, func(q *store.Queries) error {
		n, err := q.InsertFilesCryptProblem(ctx, store.InsertFilesCryptProblemParams{PassID: row.PassID, ObjectKey: key, Kind: string(kind), Now: now})
		if err != nil || n != 1 {
			return err
		}
		return q.AddFilesCryptProblem(ctx, now)
	})
	if err != nil {
		e.log().Warn("files encryption: note a problem", "key", key, "err", err)
	} else {
		e.log().Warn("files encryption: a problem", "key", key, "kind", string(kind))
	}
	return outNoted
}
