package api

// The orphan sweep deletes the stored objects that nothing names any more:
// what a crash left between a commit and the delete that follows it, or
// between storing an object and the commit that records it, in the rare
// cases the bookkeeping of blobs.go does not cover (an older version of
// Orrby, a database edited by hand). It is the only code that deletes an
// object no row asked to delete, so it keeps an object at the least doubt:
//
//   - only keys Orrby makes are listed (storage.Lister): never a foreign
//     file, a link, tmp/, backups/, secret.key or the database;
//   - only objects older than orphanGrace by the storage's own date; a date
//     in the future is young;
//   - the database is read after the whole listing, then again for each
//     object right before its delete, in one statement: a node (alive or in
//     the trash), a thumbnail, a history event, an upload intent or a
//     pending delete keeps it, as does a finish or a thumbnail this process
//     is storing. Every writer names a key in the database (or in memory)
//     before the object exists, and forgets it only after the object is
//     gone, so an object that is in use when it is listed is still named
//     when it is read again;
//   - a database older than the storage (a copy put back by a roll back, a
//     database restored alone) does not name the files added since: the
//     marker (sweepMarkerKey) holds the token of the database that last
//     swept the storage, and a tour that finds another token deletes
//     nothing, tour after tour, until an administrator removes the marker;
//   - a listing that fails or ends early, a database error, or more orphans
//     than orphanBulkMax, or than orphanBulkFew and a fifth of the objects,
//     deletes nothing for the tour. It is a last fence, not a protection:
//     fewer orphans than that go, whatever left them.
//
// The dates only decide when an object may go, never whether it is in use:
// an adopted upload keeps the date of its last written byte (hours or days
// before its finish), a clock moved forward makes everything look old; the
// database read covers both.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

const (
	// orphanGrace is how old, by the storage's date, an object must be
	// before the sweep may delete it.
	orphanGrace = 24 * time.Hour
	// orphanBulkMax is the most orphans one tour deletes; more, or more than
	// a fifth of the objects listed, and the tour deletes nothing: that many
	// orphans is not a crash, it is a storage shared with another Orrby or
	// a database older than the storage. It also bounds the memory.
	orphanBulkMax = 1000
	// orphanBulkFew orphans are always believable, whatever the share: a
	// small store with a crash's leftovers.
	orphanBulkFew = 10

	// sweepMarkerKey is the object of the managed storage that holds the
	// sweep token of the database that last swept it. No key Orrby makes
	// is the nil UUID (they are version 4); the sweep never lists it.
	// docs/upgrade.md names it: an administrator removes it to let the
	// sweep run again. S3 keeps it plain in every state of the encryption
	// (storage.SweepMarkerKey, R1).
	sweepMarkerKey = storage.SweepMarkerKey
	// sweepTokenSetting is the database's token; sweepNextTokenSetting the
	// one being written to the marker (a crash in between keeps both).
	sweepTokenSetting     = "orphan_sweep_token"
	sweepNextTokenSetting = "orphan_sweep_token_next"
)

// orphanState is the outcome of the last tour, for the administration
// page, and the lock that keeps two tours from running at once.
type orphanState struct {
	run  sync.Mutex
	mu   sync.Mutex
	last *orphanStats
}

// orphanStats counts what a tour saw and did.
type orphanStats struct {
	At time.Time
	// Seen objects with a key of Orrby, in all the stores listed.
	Seen int
	// Kept: younger than orphanGrace (or dated in the future); named by a
	// node, thumbnail or history event; named by an upload intent or a
	// pending delete (or being stored by this process); named again when
	// read just before the delete (Raced); gone before the delete (Gone).
	Recent, InUse, Queued, Raced, Gone int
	// Deleted orphans.
	Deleted int
	// Held says why the tour stopped before its end ("" if it did not).
	Held string
}

// SweepOrphansEvery marks the storage, then runs the sweep first after
// first, then every interval, until ctx is done. A tour stopped by ctx
// deletes nothing more.
// The scheduler runs MarkStorageAtStart, then SweepOrphans on the same
// terms.
func (s *Server) SweepOrphansEvery(ctx context.Context, first, every time.Duration) {
	s.markStorageAtStart(ctx)
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.sweepOrphans(ctx)
		t.Reset(every)
	}
}

// MarkStorageAtStart gives the storage a new sweep token; run once at
// start, before the first SweepOrphans.
func (s *Server) MarkStorageAtStart(ctx context.Context) { s.markStorageAtStart(ctx) }

// SweepOrphans runs one tour of the orphan sweep. A tour stopped by ctx
// deletes nothing more.
func (s *Server) SweepOrphans(ctx context.Context) { s.sweepOrphans(ctx) }

// sweepStore is a store the sweep lists, and how its keys are written in
// the database.
type sweepStore struct {
	name   string
	st     storage.Storage
	lister storage.Lister
	// marked: the store holds the sweep marker (the managed storage).
	marked bool
	// dbKey turns a listed key into the database's; false for an object
	// this store should not hold (never deleted).
	dbKey func(key string) (string, bool)
}

// sweepStores returns the managed storage and the store of the thumbnails
// of mounted spaces (their files are never in either: they are the
// folder's own). A store that cannot list is left out. The managed storage
// is read once: the tour lists, checks the marker and deletes in the same
// one, even if the S3 settings change meanwhile.
func (s *Server) sweepStores() []sweepStore {
	var out []sweepStore
	managed := s.currentStorage()
	if l, ok := managed.(storage.Lister); ok {
		out = append(out, sweepStore{name: "storage", st: managed, lister: l, marked: true,
			dbKey: func(k string) (string, bool) { return k, true }})
	}
	if s.previews != nil && s.previews.mountedDir != "" {
		if st, err := s.previews.mountedStore(); err == nil {
			if l, ok := st.(storage.Lister); ok {
				out = append(out, sweepStore{name: "thumbnails of mounted spaces", st: st, lister: l,
					dbKey: func(k string) (string, bool) {
						id, ok := strings.CutPrefix(k, storage.ThumbPrefix)
						return mountedThumbPrefix + id, ok
					}})
			}
		}
	}
	return out
}

// orphanOld reports whether an object dated modTime may be deleted at now.
func orphanOld(modTime, now time.Time) bool { return now.Sub(modTime) > orphanGrace }

// orphanTooMany reports whether n orphans among seen objects are too many
// to be crash leftovers.
func orphanTooMany(n, seen int) bool {
	return n > orphanBulkMax || n > orphanBulkFew && n*5 > seen
}

// keptReason says why the sweep keeps an object.
type keptReason int

const (
	notKept keptReason = iota
	keptInUse
	keptQueued
)

// orphanKept reads, in one statement, whether anything names the database
// key, after this process's own finishes and thumbnails being stored.
func (s *Server) orphanKept(ctx context.Context, dbKey string) (keptReason, error) {
	if s.isStoring(dbKey) || s.previews.isStoring(dbKey) {
		return keptQueued, nil
	}
	refs, err := s.q.BlobKeyRefs(ctx, sql.NullString{String: dbKey, Valid: true})
	switch {
	case err != nil:
		return keptInUse, err
	case refs.InUse != 0:
		return keptInUse, nil
	case refs.Queued != 0:
		return keptQueued, nil
	}
	return notKept, nil
}

type orphan struct {
	store      int
	key, dbKey string
}

// sweepOrphans runs one tour and returns what it did (also logged, and
// kept for the administration page).
func (s *Server) sweepOrphans(ctx context.Context) orphanStats {
	st := orphanStats{At: s.now()}
	if !s.orphans.run.TryLock() {
		st.Held = "a sweep is already running"
		return st
	}
	defer s.orphans.run.Unlock()
	defer s.recordSweep(ctx, &st)
	if held := s.sweepHeldByMove(ctx); held != "" {
		st.Held = held
		return st
	}
	lastMove, err := s.lastStorageMoveID(ctx)
	if err != nil {
		st.Held = fmt.Sprintf("the storage move could not be read, nothing deleted: %v", err)
		return st
	}
	stores := s.sweepStores()
	var found []orphan
	marked := -1
	for i, ss := range stores {
		err := ss.lister.List(ctx, func(o storage.Listed) error {
			if ss.marked && o.Key == sweepMarkerKey {
				return nil
			}
			dbKey, ours := ss.dbKey(o.Key)
			if !ours {
				return nil
			}
			st.Seen++
			if !orphanOld(o.Info.ModTime, s.now()) {
				st.Recent++
				return nil
			}
			why, err := s.orphanKept(ctx, dbKey)
			if err != nil {
				return fmt.Errorf("read the database: %w", err)
			}
			switch why {
			case keptInUse:
				st.InUse++
			case keptQueued:
				st.Queued++
			default:
				if len(found) <= orphanBulkMax {
					found = append(found, orphan{store: i, key: o.Key, dbKey: dbKey})
				}
			}
			return nil
		})
		if errors.Is(err, storage.ErrNotListable) {
			s.logger.Info("orphan sweep: a store is not swept", "store", ss.name, "reason", err.Error())
			continue
		}
		if err != nil {
			st.Held = fmt.Sprintf("listing the %s failed, nothing deleted: %v", ss.name, err)
			return st
		}
		if ss.marked {
			marked = i
		}
	}
	if orphanTooMany(len(found), st.Seen) {
		st.Held = fmt.Sprintf("%d orphans among %d objects is more than a crash leaves: nothing deleted "+
			"(is another Orrby using this storage, or was an older database put back?)", len(found), st.Seen)
		return st
	}
	// A storage move begun during the listing: held as well, before the
	// marker changes (the move writes the current token on its target).
	// One that began and switched while the tour listed holds too: the
	// store listed is then its old storage, and rolling the marker there
	// would leave the new one with a token the database no longer has.
	if held := s.sweepHeldByMove(ctx); held != "" {
		st.Held = held
		return st
	}
	if id, err := s.lastStorageMoveID(ctx); err != nil || id != lastMove {
		st.Held = "a storage move began during the sweep: nothing deleted"
		return st
	}
	// Right before the deletes: a tour held above changes no token.
	if marked >= 0 {
		held, err := s.rollSweepMarker(ctx, stores[marked].st)
		if err != nil {
			st.Held = fmt.Sprintf("the sweep marker could not be checked, nothing deleted: %v", err)
			return st
		}
		if held != "" {
			st.Held = held
			return st
		}
	}
	for _, o := range found {
		if err := s.deleteOrphan(ctx, stores[o.store].st, o, &st); err != nil {
			st.Held = fmt.Sprintf("stopped after %d deletes: %v", st.Deleted, err)
			return st
		}
	}
	return st
}

// deleteOrphan reads the database again, then the object's date, and
// deletes it if both still say it is an orphan.
func (s *Server) deleteOrphan(ctx context.Context, st storage.Storage, o orphan, stats *orphanStats) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// A backup of the server holds the deletes (backup_hold.go): the tour
	// stops, the next one takes the rest.
	end, ok := s.deleteHold.begin()
	if !ok {
		return errDeletesHeld
	}
	defer end()
	why, err := s.orphanKept(ctx, o.dbKey)
	if err != nil {
		return fmt.Errorf("read the database: %w", err)
	}
	if why != notKept {
		stats.Raced++
		return nil
	}
	info, err := st.Stat(ctx, o.key)
	if errors.Is(err, storage.ErrNotFound) {
		stats.Gone++
		return nil
	}
	if err != nil {
		return err
	}
	if !orphanOld(info.ModTime, s.now()) {
		stats.Recent++
		return nil
	}
	if err := st.Delete(ctx, o.key); err != nil {
		return err
	}
	stats.Deleted++
	s.logger.Info("orphan sweep: deleted an object nothing names", "key", o.dbKey,
		"size", info.Size, "modified", info.ModTime.UTC().Format(time.RFC3339))
	return nil
}

// recordSweep logs the tour and keeps it for the administration page.
func (s *Server) recordSweep(ctx context.Context, st *orphanStats) {
	attrs := []any{
		slog.Int("seen", st.Seen), slog.Int("deleted", st.Deleted),
		slog.Int("kept_recent", st.Recent), slog.Int("kept_in_use", st.InUse),
		slog.Int("kept_queued", st.Queued), slog.Int("kept_raced", st.Raced), slog.Int("gone", st.Gone),
	}
	switch {
	case st.Held != "" && ctx.Err() != nil:
		s.logger.Info("orphan sweep stopped by the shutdown", append(attrs, slog.String("held", st.Held))...)
	case st.Held != "":
		s.logger.Warn("orphan sweep held", append(attrs, slog.String("held", st.Held))...)
	default:
		s.logger.Info("orphan sweep", attrs...)
	}
	cp := *st
	s.orphans.mu.Lock()
	s.orphans.last = &cp
	s.orphans.mu.Unlock()
}

// orphanSweepJSON is the last tour on the administration page.
type orphanSweepJSON struct {
	At      int64  `json:"at"` // Unix seconds
	Seen    int    `json:"seen"`
	Deleted int    `json:"deleted"`
	Kept    int    `json:"kept"`
	Held    string `json:"held,omitempty"`
}

func (s *Server) lastSweepJSON() *orphanSweepJSON {
	s.orphans.mu.Lock()
	defer s.orphans.mu.Unlock()
	l := s.orphans.last
	if l == nil {
		return nil
	}
	return &orphanSweepJSON{At: l.At.Unix(), Seen: l.Seen, Deleted: l.Deleted,
		Kept: l.Recent + l.InUse + l.Queued + l.Raced, Held: l.Held}
}

// markStorageAtStart gives the database and the storage a new sweep token
// when the server starts, so that a copy of the database taken before this
// start (the copy before a migration) no longer matches the storage. Only
// for a storage the sweep lists; a failure is left to the first tour.
func (s *Server) markStorageAtStart(ctx context.Context) {
	if held := s.sweepHeldByMove(ctx); held != "" {
		s.logger.Info("orphan sweep: the storage is not marked at the start", "held", held)
		return
	}
	st := s.currentStorage()
	l, ok := st.(storage.Lister)
	if !ok {
		return
	}
	errFirst := errors.New("first object")
	if err := l.List(ctx, func(storage.Listed) error { return errFirst }); err != nil && !errors.Is(err, errFirst) {
		return
	}
	held, err := s.rollSweepMarker(ctx, st)
	switch {
	case err != nil:
		s.logger.Warn("orphan sweep: the marker could not be written at the start", "error", err.Error())
	case held != "":
		s.logger.Warn("orphan sweep held", "held", held)
		s.renewSyncForOlderDatabase(ctx, st)
	}
}

// rollSweepMarker compares the marker of st with this database's token.
// When the marker names another database it returns why the sweep holds,
// and changes nothing: every tour holds until an administrator removes the
// marker. Otherwise (no marker yet, or removed by hand) both get a new
// token: the database first as the next one, then the marker, then the
// database's own, so a crash between two steps leaves tokens that agree.
func (s *Server) rollSweepMarker(ctx context.Context, st storage.Storage) (string, error) {
	cur, err := s.sweepSetting(ctx, sweepTokenSetting)
	if err != nil {
		return "", err
	}
	next, err := s.sweepSetting(ctx, sweepNextTokenSetting)
	if err != nil {
		return "", err
	}
	mark, err := readSweepMarker(ctx, st)
	if err != nil {
		return "", err
	}
	if mark != "" && mark != cur && mark != next {
		return fmt.Sprintf("the storage was last swept by another database (a copy of the database put "+
			"back, or another Orrby on the same storage): nothing deleted until an administrator checks it "+
			"and removes the marker object %s (see \"Roll back\" in docs/upgrade.md)", sweepMarkerKey), nil
	}
	tok := rand.Text()
	if err := s.setSweepSetting(ctx, sweepNextTokenSetting, tok); err != nil {
		return "", err
	}
	if err := s.writeMarkerGated(ctx, st, tok); err != nil {
		return "", err
	}
	return "", s.setSweepSetting(ctx, sweepTokenSetting, tok)
}

// writeMarkerGated writes tok to the marker of st inside the Holder's
// gate (beginWrite): a storage move's freeze waits for it, and it waits for
// the freeze. It goes to st, the store the tour listed and checked, never
// to the one beginWrite returns: the marker belongs with the objects the
// tour deletes. st is never the Holder (sweepStores reads the storage
// behind it), so the write cannot wait for itself.
func (s *Server) writeMarkerGated(ctx context.Context, st storage.Storage, tok string) error {
	_, release, err := s.beginWrite(ctx)
	if err != nil {
		return fmt.Errorf("write the marker: %w", err)
	}
	defer release()
	if _, err := st.Put(ctx, sweepMarkerKey, strings.NewReader(tok)); err != nil {
		return fmt.Errorf("write the marker: %w", err)
	}
	return nil
}

// sweepHeldByMove says why the sweep holds for a storage move ("" when it
// does not): while a move is open before switched, the sweep neither
// deletes nor rolls the marker. Its listing of the source would race the
// copy, and a new token would no longer match the marker the move writes
// on its target. An error reading the move holds too.
func (s *Server) sweepHeldByMove(ctx context.Context) string {
	_, open, err := s.moveBeforeSwitch(ctx)
	switch {
	case err != nil:
		return fmt.Sprintf("the storage move could not be read, nothing deleted: %v", err)
	case open:
		return "a storage move is running: nothing deleted until it switches"
	}
	return ""
}

// lastStorageMoveID is the id of the latest storage move, 0 when there is
// none: a tour reads it before and after its listing.
func (s *Server) lastStorageMoveID(ctx context.Context) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM storage_move`).Scan(&id)
	return id, err
}

func (s *Server) sweepSetting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Server) setSweepSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// readSweepMarker returns the token in the marker of st, "" when there is
// none.
func readSweepMarker(ctx context.Context, st storage.Storage) (string, error) {
	o, err := st.Open(ctx, sweepMarkerKey)
	if errors.Is(err, storage.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the marker: %w", err)
	}
	defer func() { _ = o.Close() }()
	b, err := io.ReadAll(io.LimitReader(o, 256))
	if err != nil {
		return "", fmt.Errorf("read the marker: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}
