package app

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/all"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/control"
)

// stoppedSide is what `orrby list`, `orrby install` and `orrby uninstall`
// read while Orrby is stopped (control.Stopped, #119): the addons compiled
// in this binary, and the addons table of the database, read only.
type stoppedSide struct {
	dbPath string
	addons []addon.Addon
}

// Stopped is control.Stopped for the database of cfg.
func Stopped(cfg config.Config) control.Stopped {
	return stoppedSide{dbPath: cfg.DBPath(), addons: all.Addons()}
}

// manifest is an addon's manifest; one that panics answers only its id
// when it has one, and is left out otherwise.
func manifest(a addon.Addon) (m addon.Manifest, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return a.Manifest(), true
}

func (s stoppedSide) Known(id string) bool {
	for _, a := range s.addons {
		if m, ok := manifest(a); ok && m.ID == id {
			return true
		}
	}
	return false
}

// List is every compiled addon with the state of its addons row, sorted by
// id: "added" (it starts at the next start), "removed" (its data kept), or
// "" (never added, or erased).
func (s stoppedSide) List(ctx context.Context) ([]api.AddonRow, error) {
	stored, err := storedStates(ctx, s.dbPath)
	if err != nil {
		return nil, err
	}
	rows := make([]api.AddonRow, 0, len(s.addons))
	for _, a := range s.addons {
		m, ok := manifest(a)
		if !ok {
			continue
		}
		row := stored[m.ID]
		row.ID, row.Version = m.ID, m.Version
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b api.AddonRow) int { return cmp.Compare(a.ID, b.ID) })
	return rows, nil
}

// storedStates reads the addons table without migrating, locking or
// writing anything: no database (never started) or no addons table (a
// database of 0.1 not migrated yet) is no row. The database is opened
// immutable (no lock, no -wal or -shm created, which root would own) unless
// a stop left a write-ahead log: immutable would then read the main file
// without the changes still in that log (every component "never added"
// when the table itself is there). It is opened read only instead, which
// reads that log through the -shm file, and creates that file when it is
// missing: refused to root, whose -shm would keep Orrby from opening its
// database.
func storedStates(ctx context.Context, path string) (map[string]api.AddonRow, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?mode=ro&immutable=1"
	wal, werr := os.Stat(path + "-wal")
	_, serr := os.Stat(path + "-shm")
	if werr == nil && wal.Size() > 0 {
		if serr != nil && os.Geteuid() == 0 {
			return nil, fmt.Errorf("%s-wal holds changes that root cannot read without creating %s-shm, which Orrby could not open then: run the command as the user Orrby runs as, or start Orrby", path, path)
		}
		dsn = "file:" + path + "?mode=ro&_pragma=busy_timeout(5000)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	rows, err := db.QueryContext(ctx, `SELECT id, state, added_at FROM addons`)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, fmt.Errorf("read the addons of %s: %w", path, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]api.AddonRow{}
	for rows.Next() {
		var id, state string
		var addedAt int64
		if err := rows.Scan(&id, &state, &addedAt); err != nil {
			return nil, err
		}
		// added_at as the page shows it: what an erase saved now expects.
		out[id] = api.AddonRow{State: state, AddedAt: time.Unix(addedAt, 0).UTC().Format(time.RFC3339)}
	}
	return out, rows.Err()
}
