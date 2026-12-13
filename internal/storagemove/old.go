package storagemove

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/storage"
)

func nullNow(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }

// oldLocation is the old storage the settings keep (storage.old.*); Kind ""
// when there is none.
func (e *Engine) oldLocation(ctx context.Context) (Location, error) {
	kind, err := e.h.Queries().GetSetting(ctx, storage.SettingOldKind)
	if noRows(err) {
		return Location{}, nil
	}
	if err != nil {
		return Location{}, err
	}
	if kind != storage.KindS3 {
		return Location{Kind: kind}, nil
	}
	return readS3Location(ctx, e.h.Queries(), oldS3Settings)
}

// oldStorage builds the old storage: the folder of the files on this disk,
// or the S3 of storage.old.* with the keys s3.old.*.
func (e *Engine) oldStorage(ctx context.Context) (storage.Storage, error) {
	loc, err := e.oldLocation(ctx)
	if err != nil {
		return nil, err
	}
	if e.hooks.old != nil {
		return e.hooks.old, nil
	}
	switch loc.Kind {
	case storage.KindLocal:
		return storage.NewLocal(e.localRoot())
	case storage.KindS3:
		return e.buildS3(ctx, loc, storage.SecretS3OldAccessKey, storage.SecretS3OldSecretKey)
	}
	return nil, errors.New("storagemove: no old storage")
}

// EraseOld starts the erase of the old storage (switched → old_deleting),
// once EraseOldVerdict allows it and the old storage answers a test Stat
// (A7). The checks by listing (A1) come after, in the loop.
func (e *Engine) EraseOld(ctx context.Context, by int64) (store.StorageMove, error) {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	m, err := e.open(ctx)
	if err != nil {
		return m, err
	}
	_, status, cur, err := e.current(ctx)
	if err != nil {
		return m, err
	}
	old, err := e.oldLocation(ctx)
	if err != nil {
		return m, err
	}
	if ref := EraseOldVerdict(State(m.State), old.Target(), cur.Target(), status.State == storage.StateReady,
		e.h.BackupRunning()); ref != RefuseNone {
		if ref == RefuseBadState {
			return m, ErrBadState
		}
		return m, &RefusedError{Refusal: ref}
	}
	st, err := e.oldStorage(ctx)
	if err != nil {
		return m, errors.Join(ErrOldUnreachable, err)
	}
	probe := MarkerKey
	if rows, err := e.h.Queries().ListStorageMoveKeys(ctx, store.ListStorageMoveKeysParams{MoveID: m.ID, Limit: 1}); err == nil && len(rows) > 0 {
		probe = rows[0].ObjectKey
	}
	if _, err := st.Stat(ctx, probe); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return m, errors.Join(ErrOldUnreachable, err)
	}
	if !e.setState(ctx, m.ID, Switched, OldDeleting, "", "") {
		return m, ErrBadState
	}
	e.poke()
	return e.h.Queries().GetOpenStorageMove(ctx)
}

// ForgetOld forgets the old storage without erasing anything there
// (switched → old_forgotten, A7): the settings and its keys go, in one
// transaction with the row.
func (e *Engine) ForgetOld(ctx context.Context, by int64) (store.StorageMove, error) {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	m, err := e.open(ctx)
	if err != nil {
		return m, err
	}
	if State(m.State) != Switched {
		return m, ErrBadState
	}
	old, err := e.oldLocation(ctx)
	if err != nil {
		return m, err
	}
	count, err := e.h.Queries().CountStorageMoveKeys(ctx, m.ID)
	if err != nil {
		return m, err
	}
	if err := e.closeOld(ctx, m.ID, Switched, OldForgotten); err != nil {
		return m, err
	}
	e.audit(ctx, by, audit.StorageOldForgotten, map[string]any{"kind": old.Kind, "objects": count.Objects})
	return e.h.Queries().GetLastStorageMove(ctx)
}

// closeOld ends the move in to and forgets the old storage's settings and
// keys, in one transaction; then the rows of storage_move_keys go.
func (e *Engine) closeOld(ctx context.Context, id int64, from, to State) error {
	// The forgetting runs on a request's context: one whose session ended
	// forgets nothing (#352).
	if err := inflight.Cause(ctx); err != nil {
		return err
	}
	tx, err := e.h.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := e.h.Queries().WithTx(tx)
	n, err := q.SetStorageMoveEnded(ctx, store.SetStorageMoveEndedParams{State: string(to), Now: nullNow(e.now()), ID: id, FromState: string(from)})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrBadState
	}
	for _, k := range append([]string{storage.SettingOldKind}, oldS3Settings[:]...) {
		if _, err := q.DeleteSetting(ctx, k); err != nil {
			return err
		}
	}
	if _, err := e.h.Vault().DeletePrefixTx(ctx, tx, "s3.old."); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return e.dropKeys(ctx, id)
}

// eraseStopped goes back to switched with the reason (A1, A7).
func (e *Engine) eraseStopped(ctx context.Context, id int64, reason, key string, err error) {
	e.log().Warn("storage move: the erase of the old storage stopped", "reason", reason, "err", err)
	e.setState(ctx, id, OldDeleting, Switched, reason, key)
}

var errStopList = errors.New("storagemove: stop the listing")

// eraseOld erases from the old storage the keys of storage_move_keys and
// the marker, nothing else; always from the top of the list (A13). Before
// the first Delete: the current storage must hold every key the database
// names, and no object of the old one may have changed after the switch.
func (e *Engine) eraseOld(ctx context.Context, m store.StorageMove) {
	q := e.h.Queries()
	if err := q.ResetStorageMoveOldErased(ctx, store.ResetStorageMoveOldErasedParams{UpdatedAt: e.now(), ID: m.ID}); err != nil {
		e.log().Error("storage move: reset the erase count", "err", err)
		return
	}
	oldLoc, err := e.oldLocation(ctx)
	if err != nil {
		e.eraseStopped(ctx, m.ID, "erase_failed", "", err)
		return
	}
	old, err := e.oldStorage(ctx)
	if err != nil {
		e.eraseStopped(ctx, m.ID, "erase_failed", "", err)
		return
	}
	cur, _ := e.h.Holder().Current()
	missing, err := e.currentMissing(ctx, m.ID, cur)
	if err != nil {
		e.eraseStopped(ctx, m.ID, "erase_failed", "", err)
		return
	}
	if missing != "" {
		e.eraseStopped(ctx, m.ID, "current_incomplete", missing, nil)
		return
	}
	switchedAt := m.SwitchedAt.Int64
	perKey := true
	if l, ok := old.(storage.Lister); ok {
		changed := false
		err := l.List(ctx, func(o storage.Listed) error {
			if o.Info.ModTime.Unix() > switchedAt {
				changed = true
				return errStopList
			}
			return nil
		})
		switch {
		case changed:
			e.eraseStopped(ctx, m.ID, "old_in_use", "", nil)
			return
		case errors.Is(err, storage.ErrNotListable):
		case err != nil:
			e.eraseStopped(ctx, m.ID, "erase_failed", "", err)
			return
		default:
			perKey = false
		}
	}
	// keep tells whether key must stay: an old S3 that does not list has
	// each key checked just before its Delete.
	kept := 0
	keep := func(key string) (bool, error) {
		if !perKey {
			return false, nil
		}
		info, err := old.Stat(ctx, key)
		switch {
		case errors.Is(err, storage.ErrNotFound):
			return false, nil
		case err != nil:
			return false, err
		}
		if info.ModTime.Unix() > switchedAt {
			kept++
			return true, nil
		}
		return false, nil
	}
	after := ""
	for {
		rows, err := q.ListStorageMoveKeys(ctx, store.ListStorageMoveKeysParams{MoveID: m.ID, After: after, Limit: e.t.page})
		if err != nil {
			e.eraseStopped(ctx, m.ID, "erase_failed", "", err)
			return
		}
		del := make([]string, 0, len(rows))
		for _, k := range rows {
			stay, err := keep(k.ObjectKey)
			if err != nil {
				e.eraseStopped(ctx, m.ID, "erase_failed", "", err)
				return
			}
			if !stay {
				del = append(del, k.ObjectKey)
			}
		}
		if err := deleteKeys(ctx, old, del); err != nil {
			e.eraseStopped(ctx, m.ID, "erase_failed", "", err)
			return
		}
		if err := q.AddStorageMoveOldErased(ctx, store.AddStorageMoveOldErasedParams{
			OldErasedKeys: int64(len(del)), UpdatedAt: e.now(), ID: m.ID,
		}); err != nil {
			e.eraseStopped(ctx, m.ID, "erase_failed", "", err)
			return
		}
		if int64(len(rows)) < e.t.page {
			break
		}
		after = rows[len(rows)-1].ObjectKey
	}
	stay, err := keep(MarkerKey)
	if err == nil && !stay {
		err = old.Delete(ctx, MarkerKey)
	}
	if err != nil {
		e.eraseStopped(ctx, m.ID, "erase_failed", "", err)
		return
	}
	if kept > 0 {
		e.eraseStopped(ctx, m.ID, "old_in_use", "", nil)
		return
	}
	if oldLoc.Kind == storage.KindLocal {
		root := e.localRoot()
		if e.hooks.old != nil {
			root = e.hooks.oldRoot
		}
		removeEmptyDirs(root)
	}
	count, err := q.CountStorageMoveKeys(ctx, m.ID)
	if err != nil {
		e.eraseStopped(ctx, m.ID, "erase_failed", "", err)
		return
	}
	if err := e.closeOld(ctx, m.ID, OldDeleting, OldDeleted); err != nil {
		e.eraseStopped(ctx, m.ID, "erase_failed", "", err)
		return
	}
	e.audit(ctx, 0, audit.StorageOldErased, map[string]any{"kind": oldLoc.Kind, "objects": count.Objects})
	e.log().Info("storage move: the old storage is erased", "objects", count.Objects)
}

// currentMissing lists the current storage and returns the first key of
// storage_move_keys that the database still names and that the current
// storage does not hold with its size ("" when none).
func (e *Engine) currentMissing(ctx context.Context, id int64, cur storage.Storage) (string, error) {
	l, ok := cur.(storage.Lister)
	if !ok {
		return "", storage.ErrNotListable
	}
	held := map[string]int64{}
	if err := l.List(ctx, func(o storage.Listed) error {
		held[o.Key] = o.Info.Size
		return nil
	}); err != nil {
		return "", err
	}
	after := ""
	for {
		rows, err := e.h.Queries().ListStorageMoveKeys(ctx, store.ListStorageMoveKeysParams{MoveID: id, After: after, Limit: e.t.page})
		if err != nil {
			return "", err
		}
		for _, k := range rows {
			if size, ok := held[k.ObjectKey]; ok && size == k.Size {
				continue
			}
			refs, err := e.h.Queries().BlobKeyRefs(ctx, sql.NullString{String: k.ObjectKey, Valid: true})
			if err != nil {
				return "", err
			}
			if refs.InUse > 0 {
				return k.ObjectKey, nil
			}
		}
		if int64(len(rows)) < e.t.page {
			return "", nil
		}
		after = rows[len(rows)-1].ObjectKey
	}
}

// removeEmptyDirs removes the folders objects/xx and thumbs/xx left empty:
// os.Remove fails on a folder that is not, so nothing else goes.
func removeEmptyDirs(root string) {
	for _, top := range []string{"objects", "thumbs"} {
		subs, err := os.ReadDir(filepath.Join(root, top))
		if err != nil {
			continue
		}
		for _, s := range subs {
			if s.IsDir() && len(s.Name()) == 2 {
				_ = os.Remove(filepath.Join(root, top, s.Name()))
			}
		}
	}
}
