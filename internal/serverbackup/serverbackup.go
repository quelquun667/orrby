// Package serverbackup writes and reads the backup of a whole Orrby server
// (owner's decision, 2026-12-04, issue #23): one file, encrypted with a
// passphrase in the age format (internal/agecrypt), that holds a tar stream
// of, in this order and nothing else:
//
//	manifest.json   what the backup holds (Manifest)
//	secret.key      the key of the secret store
//	orrby.db        a consistent copy of the database (VACUUM INTO)
//	objects/<key>   every object of the storage that the copy names, thumbnails excepted
//	end.json        the closing record (End): an archive without it is incomplete
//
// Nothing is ever held whole in memory: objects are streamed one at a time.
//
// This file is the shared skeleton: its exported names are the contract the
// server (internal/api, internal/control) and the setup's restore build on.
// Change a signature only with the coordinator's agreement.
package serverbackup

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// FormatVersion is the version of the layout above, in Manifest.Format.
const FormatVersion = 1

// Ext ends the name of every backup.
const Ext = ".orrby"

// MinPassphrase is the shortest passphrase accepted, in characters: the rule
// of the personal archive.
const MinPassphrase = 12

// MaxMissing bounds the keys End.Missing lists; End.MissingCount counts them all.
const MaxMissing = 1000

// Steps of Progress.
const (
	StepDatabase = "database" // the copy of the database (backup), or its restore
	StepObjects  = "objects"  // the objects
	StepInstall  = "install"  // restore only: the restored files put in place
)

var (
	// ErrPassphraseTooShort: fewer than MinPassphrase characters.
	ErrPassphraseTooShort = errors.New("serverbackup: the passphrase is shorter than 12 characters")
	// ErrPassphrase: the archive does not open with this passphrase.
	ErrPassphrase = errors.New("serverbackup: wrong passphrase")
	// ErrNotBackup: not an Orrby server backup, or one this binary cannot
	// read (another FormatVersion, an entry out of place, a size that
	// disagrees with the manifest).
	ErrNotBackup = errors.New("serverbackup: not an Orrby server backup")
	// ErrIncomplete: the archive ends before end.json.
	ErrIncomplete = errors.New("serverbackup: the archive ends before its closing record")
	// ErrTooNew: the backup's schema is newer than this binary knows.
	ErrTooNew = errors.New("serverbackup: the backup comes from a newer version of Orrby")
	// ErrNoSpace: not enough free space for what must be written.
	ErrNoSpace = errors.New("serverbackup: not enough free space")

	errNotImplemented = errors.New("serverbackup: not implemented yet")
)

// StorageInfo says where the objects of the backed-up server were: never a key.
type StorageInfo struct {
	Kind     string `json:"kind"` // "local" or "s3"
	Endpoint string `json:"endpoint,omitempty"`
	Bucket   string `json:"bucket,omitempty"`
	Prefix   string `json:"prefix,omitempty"`
}

// Mount is a mounted space of the backed-up server: its files are not in the
// backup, only its settings (in the database).
type Mount struct {
	Name string `json:"name"`
	Path string `json:"path"` // as the database names it, e.g. /mnt/photos
}

// Manifest is the archive's first entry, manifest.json.
type Manifest struct {
	Format        int         `json:"format"`
	OrrbyVersion  string      `json:"orrby_version"`
	Schema        int64       `json:"schema"`
	CreatedAt     time.Time   `json:"created_at"`
	Storage       StorageInfo `json:"storage"`
	Accounts      int64       `json:"accounts"`
	Spaces        int64       `json:"spaces"`
	Objects       int64       `json:"objects"`
	ObjectBytes   int64       `json:"object_bytes"`
	DatabaseBytes int64       `json:"database_bytes"`
	Mounts        []Mount     `json:"mounts"`
	Components    []string    `json:"components"`
}

// End is the archive's last entry, end.json.
type End struct {
	Objects      int64    `json:"objects"`
	ObjectBytes  int64    `json:"object_bytes"`
	Missing      []string `json:"missing"` // keys the copy names that the storage did not have
	MissingCount int64    `json:"missing_count"`
}

// Estimate is what a backup of the server would hold, from the live database.
type Estimate struct {
	DatabaseBytes int64 `json:"database_bytes"`
	Objects       int64 `json:"objects"`
	ObjectBytes   int64 `json:"object_bytes"`
}

// Progress is reported while a backup is written or restored.
type Progress struct {
	Step         string `json:"step"`
	ObjectsDone  int64  `json:"objects_done"`
	ObjectsTotal int64  `json:"objects_total"`
	BytesDone    int64  `json:"bytes_done"`
	BytesTotal   int64  `json:"bytes_total"`
}

// CheckPassphrase returns ErrPassphraseTooShort for a passphrase shorter
// than MinPassphrase characters, nil otherwise. Pure.
func CheckPassphrase(passphrase string) error { return errNotImplemented }

// EstimateOf measures the database and the objects it names.
func EstimateOf(ctx context.Context, db *sql.DB) (Estimate, error) {
	return Estimate{}, errNotImplemented
}

// Snapshot copies db into a new file of dir (VACUUM INTO), after checking
// the free space, and returns its path: a consistent copy, which the caller
// removes once Write returns. Storage deletions must be held from before
// Snapshot until Write returns (the caller's job).
func Snapshot(ctx context.Context, db *sql.DB, dir string) (string, error) {
	return "", errNotImplemented
}

// Source is what Write puts in the archive.
type Source struct {
	DatabaseCopy string          // a path Snapshot returned
	SecretKey    []byte          // the content of secret.key
	Storage      storage.Storage // where the objects are read
	OrrbyVersion string
	Now          func() time.Time // Manifest.CreatedAt; nil: time.Now
}

// Write writes the backup of src into dst, encrypted with passphrase, and
// returns its manifest and closing record. An object the copy names that the
// storage does not have is listed in End.Missing, not an error. progress may
// be nil. On an error, what was written to dst is not a usable backup.
func Write(ctx context.Context, dst io.Writer, passphrase string, src Source, progress func(Progress)) (Manifest, End, error) {
	return Manifest{}, End{}, errNotImplemented
}

// ReadManifest opens the archive with passphrase and returns its manifest,
// reading nothing past it.
func ReadManifest(ctx context.Context, r io.Reader, passphrase string) (Manifest, error) {
	return Manifest{}, errNotImplemented
}

// Check reads the whole archive and verifies it (every entry, its order and
// size, the closing record), writing nothing anywhere.
func Check(ctx context.Context, r io.Reader, passphrase string, progress func(Progress)) (Manifest, End, error) {
	return Manifest{}, End{}, errNotImplemented
}

// Target is where Restore puts a backup.
type Target struct {
	// DataDir is the data folder. The database and the key are written to
	// its staging folder, and Recover puts them in place at the next start.
	DataDir string
	// KnownSchema is the newest schema this binary knows: a newer backup is
	// refused with ErrTooNew before anything is written.
	KnownSchema int64
	// Storage opens the storage that the restored database names (the local
	// folder under DataDir/files, or its bucket), from the restored database
	// and key in the staging folder. The objects are written there.
	Storage func(ctx context.Context, dbPath string, key []byte) (storage.Storage, error)
}

// Restore reads the archive and writes it to t: the database and the key to
// the staging folder, the objects to the storage. An object already there
// with the same size is kept. It ends by marking the staging folder ready;
// nothing replaces the running server's files until Recover runs.
func Restore(ctx context.Context, r io.Reader, passphrase string, t Target, progress func(Progress)) (Manifest, End, error) {
	return Manifest{}, End{}, errNotImplemented
}

// Recover runs at every start, before the database is opened: it puts a
// ready restore in place (the current database and key moved aside first),
// or removes an unfinished one. A stop at any moment leaves either the
// server as it was or the restored one, never a mix. restored reports that a
// restore was put in place.
func Recover(dataDir string, logger *slog.Logger) (restored bool, err error) {
	return false, errNotImplemented
}

// FileName is the name of a backup taken at t:
// orrby-backup-YYYYMMDDTHHMMSSZ.orrby (UTC). Pure.
func FileName(t time.Time) string { return "" }

// ParseName returns the time in a name FileName made, and false for any other
// name. Pure.
func ParseName(name string) (time.Time, bool) { return time.Time{}, false }

// ToRemove returns, among names, the backups (ParseName) to remove so that
// the keep newest remain, never protect and never a name ParseName refuses.
// Pure.
func ToRemove(names []string, keep int, protect string) []string { return nil }
