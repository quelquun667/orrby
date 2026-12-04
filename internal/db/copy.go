package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ErrNoSpace is wrapped by the refusal of a copy of the database for lack
// of free space (CopyTo, BackupBefore, the copy before a migration).
var ErrNoSpace = errors.New("db: not enough free space for a copy of the database")

// ErrNotOrrby is wrapped by CheckCopy's refusal of a file Orrby did not
// write: tables but no goose version table, or no schema at all.
var ErrNotOrrby = errors.New("db: not an Orrby database")

// spaceError keeps the message the copies have always given, and is
// ErrNoSpace for errors.Is.
type spaceError struct{ msg string }

func (e spaceError) Error() string        { return e.msg }
func (e spaceError) Is(target error) bool { return target == ErrNoSpace }

// checkFree refuses a copy of size bytes into dir when dir has less than
// size and a tenth free.
func checkFree(dir string, size uint64) error {
	free, err := freeSpace(dir)
	if err != nil {
		return fmt.Errorf("measure the free space in %s: %w", dir, err)
	}
	if need := size + size/10; free < need {
		return spaceError{fmt.Sprintf("%s free are needed in %s, there are %s; free some space or remove old copies",
			megabytes(need, true), dir, megabytes(free, false))}
	}
	return nil
}

// Size is the size of the database in bytes (page count times page size):
// what a copy of it takes, at most.
func Size(ctx context.Context, db *sql.DB) (int64, error) {
	n, err := databaseSize(ctx, db)
	if err != nil {
		return 0, err
	}
	return int64(n), nil //nolint:gosec // G115: a file size fits in an int64
}

// CopyTo writes a consistent copy of db (VACUUM INTO) to dir/name and
// returns its path, as the copy before a migration is written: the free
// space is checked first (ErrNoSpace), the copy goes to name.tmp, is
// flushed, then renamed, so a file under name is always whole, and it is
// 0600. dir is created 0700 if missing. name must be a plain file name not
// taken in dir.
func CopyTo(ctx context.Context, db *sql.DB, dir, name string) (string, error) {
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return "", fmt.Errorf("copy: invalid name %q", name)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	path := filepath.Join(dir, name)
	if err := checkPath(path); err != nil {
		return "", err
	}
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("%s already exists: Orrby does not overwrite it", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	size, err := databaseSize(ctx, db)
	if err != nil {
		return "", fmt.Errorf("measure the database: %w", err)
	}
	if err := checkFree(dir, size); err != nil {
		return "", err
	}
	if err := writeCopy(ctx, db, dir, path); err != nil {
		return "", err
	}
	return path, nil
}

// OpenReadOnly opens the database file at path without writing to it: no
// pragma of Open runs, and without a -wal file next to it no lock or -shm
// file is taken either. For a copy, or a file not yet trusted.
func OpenReadOnly(path string) (*sql.DB, error) { return openReadOnly(path) }

// CheckCopy reads the database file at path without writing to it and
// returns its schema version. It refuses a damaged file (PRAGMA
// integrity_check) and one Orrby did not write (ErrNotOrrby): tables but no
// goose version table, or no table at all.
func CheckCopy(ctx context.Context, path string) (int64, error) {
	conn, err := openReadOnly(path)
	if err != nil {
		return 0, fmt.Errorf("read database %s: %w", path, err)
	}
	defer func() { _ = conn.Close() }()
	rows, err := conn.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return 0, fmt.Errorf("check database %s: %w", path, err)
	}
	var problems []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("check database %s: %w", path, err)
		}
		if line != "ok" && len(problems) < 5 {
			problems = append(problems, line)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, fmt.Errorf("check database %s: %w", path, err)
	}
	if len(problems) > 0 {
		return 0, fmt.Errorf("database %s is damaged: %s", path, strings.Join(problems, "; "))
	}
	tracked, _, err := schemaState(ctx, conn)
	if err != nil {
		return 0, fmt.Errorf("read database %s: %w", path, err)
	}
	if !tracked {
		return 0, fmt.Errorf("%w: %s has no goose_db_version table", ErrNotOrrby, path)
	}
	var schema int64
	if err := conn.QueryRowContext(ctx,
		`SELECT coalesce(max(version_id), 0) FROM goose_db_version`).Scan(&schema); err != nil {
		return 0, fmt.Errorf("read schema version of %s: %w", path, err)
	}
	if schema <= 0 {
		return 0, fmt.Errorf("%w: %s has no migration applied", ErrNotOrrby, path)
	}
	return schema, nil
}
