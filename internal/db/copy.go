package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pressly/goose/v3"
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

// MigrationSet is a set of goose migrations kept apart from the core's: an
// addon's, with its own version table (CheckCopy).
type MigrationSet struct {
	// Table is the goose version table of the set.
	Table string
	// FS holds the set's SQL migrations.
	FS fs.FS
}

// CheckCopy reads the database file at path without writing to it and
// returns its schema version. It refuses a damaged file (PRAGMA
// integrity_check) and one Orrby did not write (ErrNotOrrby): tables but no
// goose version table, or no table at all. It also refuses a file whose
// schema is not exactly what the migrations make (ErrNotOrrby): its tables,
// indexes, triggers and views are compared, by type and name, and the SQL of
// the triggers and views, with a database migrated to the same versions, the
// core's and those of each set in addons whose version table it holds. So a
// file that adds a trigger or a view, or lacks a table, is refused before
// Orrby ever writes to it. The file is read with trusted_schema off.
func CheckCopy(ctx context.Context, path string, addons ...MigrationSet) (int64, error) {
	conn, err := openReadOnlyDSN(path, "&_pragma=trusted_schema(OFF)")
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
	if err := checkSchemaObjects(ctx, conn, schema, addons); err != nil {
		return 0, fmt.Errorf("%w: %s: %w", ErrNotOrrby, path, err)
	}
	return schema, nil
}

// masterObject is a row of sqlite_master: sql only for triggers and views.
type masterObject struct{ typ, name, sql string }

func (o masterObject) String() string { return o.typ + " " + o.name }

// masterObjects lists what sqlite_master holds, but SQLite's statistics
// tables (ANALYZE, PRAGMA optimize), which hold no code.
func masterObjects(ctx context.Context, conn *sql.DB) (map[string]masterObject, error) {
	rows, err := conn.QueryContext(ctx, `SELECT type, name, coalesce(sql, '') FROM sqlite_master`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]masterObject{}
	for rows.Next() {
		var o masterObject
		if err := rows.Scan(&o.typ, &o.name, &o.sql); err != nil {
			return nil, err
		}
		if o.typ == "table" && strings.HasPrefix(o.name, "sqlite_stat") {
			continue
		}
		if o.typ != "trigger" && o.typ != "view" {
			o.sql = ""
		}
		out[o.typ+" "+o.name] = o
	}
	return out, rows.Err()
}

// checkSchemaObjects compares the schema of conn, at core version schema,
// with a database the migrations make: the core up to schema, then each set
// whose version table conn holds, up to its version there.
func checkSchemaObjects(ctx context.Context, conn *sql.DB, schema int64, sets []MigrationSet) error {
	got, err := masterObjects(ctx, conn)
	if err != nil {
		return fmt.Errorf("read the schema: %w", err)
	}
	ref, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		return err
	}
	defer func() { _ = ref.Close() }()
	ref.SetMaxOpenConns(1) // one in-memory database
	if err := migrateTo(ctx, ref, embedded(), "", schema); err != nil {
		return fmt.Errorf("migrate a reference to schema %d: %w", schema, err)
	}
	for _, set := range sets {
		if _, ok := got["table "+set.Table]; !ok || set.FS == nil {
			continue
		}
		var v int64
		if err := conn.QueryRowContext(ctx, `SELECT coalesce(max(version_id), 0) FROM "`+
			strings.ReplaceAll(set.Table, `"`, `""`)+`"`).Scan(&v); err != nil {
			return fmt.Errorf("read the version of %s: %w", set.Table, err)
		}
		if err := migrateTo(ctx, ref, set.FS, set.Table, v); err != nil {
			return fmt.Errorf("migrate a reference of %s to %d: %w", set.Table, v, err)
		}
	}
	want, err := masterObjects(ctx, ref)
	if err != nil {
		return fmt.Errorf("read the reference schema: %w", err)
	}
	var problems []string
	for k, o := range got {
		w, ok := want[k]
		switch {
		case !ok:
			problems = append(problems, "unknown "+o.String())
		case w.sql != o.sql:
			problems = append(problems, "changed "+o.String())
		}
	}
	for k, o := range want {
		if _, ok := got[k]; !ok {
			problems = append(problems, "missing "+o.String())
		}
	}
	if len(problems) == 0 {
		return nil
	}
	slices.Sort(problems)
	if len(problems) > 5 {
		problems = append(problems[:5], fmt.Sprintf("and %d more", len(problems)-5))
	}
	return fmt.Errorf("its schema is not what the migrations make: %s", strings.Join(problems, "; "))
}

// migrateTo applies the migrations of fsys to conn up to version, with the
// version table table ("" for goose's own). A version that no migration has
// is refused: the reference cannot be built.
func migrateTo(ctx context.Context, conn *sql.DB, fsys fs.FS, table string, version int64) error {
	opts := []goose.ProviderOption{goose.WithDisableGlobalRegistry(true)}
	if table != "" {
		opts = append(opts, goose.WithTableName(table))
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, fsys, opts...)
	if errors.Is(err, goose.ErrNoMigrations) && version == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	if version > 0 && !slices.ContainsFunc(p.ListSources(), func(s *goose.Source) bool { return s.Version == version }) {
		return fmt.Errorf("no migration has version %d", version)
	}
	if version == 0 {
		// Only the version table, as goose leaves it before any migration.
		_, err = p.GetDBVersion(ctx)
		return err
	}
	_, err = p.UpTo(ctx, version)
	return err
}
