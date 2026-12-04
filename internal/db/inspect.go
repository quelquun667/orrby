package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"github.com/pressly/goose/v3"
)

// errForeignDatabase is the refusal of a database that has tables but no
// goose version table: its schema version is unknown.
func errForeignDatabase(backupDir string) error {
	return errors.New("the database has tables but no goose_db_version table, so its schema " +
		"version is unknown: Orrby wrote nothing and will not migrate it. Point ORRBY_DATA_DIR " +
		"at Orrby's own data, or restore a copy from " + backupDir)
}

// errNewerSchema is the refusal of a schema newer than the migrations known.
func errNewerSchema(current, known int64, backupDir string) error {
	return fmt.Errorf("database schema %d comes from a newer version of Orrby "+
		"(this one knows up to %d): run that newer version, or restore a copy from %s: "+
		"see \"Upgrade and roll back\" in the README", current, known, backupDir)
}

// CheckBeforeOpen reads the database at path without writing to it and
// refuses one Orrby must not open: tables without a goose version table (not
// Orrby's data), or a schema newer than this binary knows. A missing or empty
// file is a new database. It runs before Open, which switches the database
// to WAL and so rewrites its header: a refused file stays byte for byte as it
// was, and no -wal or -shm file appears next to it.
func CheckBeforeOpen(ctx context.Context, path, backupDir string) error {
	known, err := lastVersion(embedded())
	if err != nil {
		return err
	}
	return checkBeforeOpen(ctx, path, backupDir, known)
}

func checkBeforeOpen(ctx context.Context, path, backupDir string, known int64) error {
	if err := checkPath(path); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read database %s: %w", path, err)
	}
	if info.Size() == 0 {
		return nil
	}

	conn, err := openReadOnly(path)
	if err != nil {
		return fmt.Errorf("read database %s: %w", path, err)
	}
	defer func() { _ = conn.Close() }()
	tracked, hasTables, err := schemaState(ctx, conn)
	if err != nil {
		return fmt.Errorf("read database %s: %w", path, err)
	}
	if !tracked {
		if hasTables {
			return errForeignDatabase(backupDir)
		}
		return nil
	}
	var current int64
	if err := conn.QueryRowContext(ctx,
		`SELECT coalesce(max(version_id), 0) FROM goose_db_version`).Scan(&current); err != nil {
		return fmt.Errorf("read schema version of %s: %w", path, err)
	}
	if current > known {
		return errNewerSchema(current, known, backupDir)
	}
	return nil
}

// openReadOnly opens a database file without the write pragmas of Open.
// Without a -wal file next to it, nothing it holds is outside the main file:
// immutable=1 then also skips the locks and never creates a -shm file.
func openReadOnly(path string) (*sql.DB, error) { return openReadOnlyDSN(path, "") }

// openReadOnlyDSN is openReadOnly with more DSN parameters (each starting
// with "&").
func openReadOnlyDSN(path, extra string) (*sql.DB, error) {
	if err := checkPath(path); err != nil {
		return nil, err
	}
	// busy_timeout as in Open: a checkpoint or another instance holding a
	// lock for a moment must not stop the server from starting.
	dsn := "file:" + path + "?mode=ro&_pragma=busy_timeout(5000)" + extra
	if _, err := os.Lstat(path + "-wal"); errors.Is(err, fs.ErrNotExist) {
		dsn += "&immutable=1"
	}
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(1)
	if err := conn.PingContext(context.Background()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// KnownSchema is the newest schema this binary knows: the version of its
// last migration. A server backup of a newer schema is refused
// (internal/serverbackup, ErrTooNew); an older one is migrated at the next
// start, as an update.
func KnownSchema() (int64, error) { return lastVersion(embedded()) }

// lastVersion is the version of the last migration in fsys.
func lastVersion(fsys fs.FS) (int64, error) {
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return 0, err
	}
	var last int64
	for _, n := range names {
		v, err := goose.NumericComponent(filepath.Base(n))
		if err != nil {
			return 0, fmt.Errorf("migration %s: %w", n, err)
		}
		last = max(last, v)
	}
	if last == 0 {
		return 0, errors.New("no migrations")
	}
	return last, nil
}

// bootCountKey is the settings row RecordBoot increments each time the
// server starts on a migrated database.
const bootCountKey = "boot_count"

// UpdateCopyKey is the settings row that names the copy taken before an
// update of the addons began, while that update has not finished (a JSON
// object with at least "version" and "boot": see addonhost). RecordBootOf
// keeps its counter up to date.
const UpdateCopyKey = "addons_update_copy"

// RecordBoot increments the boot counter in settings and returns its new
// value. The server calls it once the migrations succeeded, before serving:
// a copy taken before a migration is only reused while the counter in the
// copy still equals the live one, so data written by an Orrby started in
// between is never left out of the copy.
func RecordBoot(ctx context.Context, db *sql.DB) (int64, error) {
	return RecordBootOf(ctx, db, "")
}

// RecordBootOf is RecordBoot for a server of the given version. In the same
// transaction, when the row of an unfinished update of the addons
// (UpdateCopyKey) is of that version and holds the previous counter, it takes
// the new one: this start is the very next one after the start that last took
// the row up, so nothing ran in between that the copy lacks. Without it, a
// start that stops between here and the addons' boot would leave a jump in
// the counter and the next start would copy again, away from the copy the
// errors name. Any other row (another version, an older counter, not JSON) is
// left as it is, and the addons close it. An empty version touches no row.
func RecordBootOf(ctx context.Context, db *sql.DB, version string) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("record the server start: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var n string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO settings (key, value) VALUES (?, '1')
		 ON CONFLICT (key) DO UPDATE SET value = CAST(CAST(value AS INTEGER) + 1 AS TEXT)
		 RETURNING value`, bootCountKey).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("record the server start: %w", err)
	}
	boot, err := strconv.ParseInt(n, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("record the server start: %w", err)
	}
	if version != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE settings SET value = json_set(value, '$.boot', ?1)
			 WHERE key = ?2 AND json_valid(value)
			   AND CASE WHEN json_valid(value) THEN json_extract(value, '$.version') = ?3
			                                    AND json_extract(value, '$.boot') = ?1 - 1 END`,
			boot, UpdateCopyKey, version); err != nil {
			return 0, fmt.Errorf("keep the copy of the unfinished update up to date: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("record the server start: %w", err)
	}
	return boot, nil
}

// BootCount reads the boot counter RecordBoot increments; 0 when the row is
// missing. The addons compare it with the one their unfinished update
// recorded, to tell a start that followed theirs from one of another Orrby.
func BootCount(ctx context.Context, db *sql.DB) (int64, error) {
	return bootCount(ctx, db)
}

// bootCount reads the boot counter; 0 when the row is missing. It fails when
// the database has no settings table.
//
// A missing row on both sides counts as equal on purpose. It only happens on
// a database never started by an Orrby that counts its starts, that is a
// build older than the counter, and every release writes it from its first
// start. Refusing to reuse in that case would take a whole new copy at every
// restart of a crash loop, and copies are only pruned after a successful
// migration: the disk would fill up.
func bootCount(ctx context.Context, db *sql.DB) (int64, error) {
	var n string
	err := db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, bootCountKey).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(n, 10, 64)
}

// copyIsCurrent reports whether the copy at path holds the live database as
// it is: the server has not started since the copy was taken, so its boot
// counter equals the live one. A copy that cannot be read, or has no
// settings table, is not current.
func copyIsCurrent(ctx context.Context, db *sql.DB, path string) (bool, string) {
	live, err := bootCount(ctx, db)
	if err != nil {
		return false, "the live boot counter cannot be read: " + err.Error()
	}
	conn, err := openReadOnly(path)
	if err != nil {
		return false, "the copy cannot be opened: " + err.Error()
	}
	defer func() { _ = conn.Close() }()
	saved, err := bootCount(ctx, conn)
	if err != nil {
		return false, "the copy's boot counter cannot be read: " + err.Error()
	}
	if saved != live {
		return false, fmt.Sprintf("the server started since the copy was taken (boot %d, now %d)", saved, live)
	}
	return true, ""
}
