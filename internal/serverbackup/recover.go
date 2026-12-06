package serverbackup

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// replaced are the files of the data folder a restore replaces: the
// database with its journal files, and the key. Those Restore writes are
// placed; the others only go aside.
var replaced = []string{entryDatabase, entryDatabase + "-wal", entryDatabase + "-shm", entryKey}

// placed are the files of the staging folder Recover puts in place.
var placed = []string{entryDatabase, entryKey}

// recoverStep, when a test sets it, is called after each step of Recover;
// an error stops Recover there, as a stop of the process would.
var recoverStep func(step string) error

// now is the clock of Recover's folder names. Tests replace it.
var now = time.Now

// Recover runs at every start, before the database is opened: it puts a
// ready restore in place (the current database and key moved aside first),
// or removes an unfinished one. A stop at any moment leaves either the
// server as it was or the restored one, never a mix. restored reports that a
// restore was put in place.
//
// The steps, each one done again or skipped when Recover runs after a stop:
//  1. without the ready mark the staging folder is removed: the server is
//     as it was;
//  2. the name of the folder for the old files,
//     backups/before-restore-<time>, is written to the staging folder
//     (aside): from here on the restore goes through;
//  3. every old file still in the data folder moves there;
//  4. the place mark is written: the data folder holds no old file;
//  5. the restored database and key move from the staging folder to the
//     data folder;
//  6. the mark PausePendingFile is written to the data folder;
//  7. the staging folder is removed.
func Recover(dataDir string, logger *slog.Logger) (restored bool, err error) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	staging := filepath.Join(dataDir, StagingDir)
	info, err := os.Lstat(staging)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("serverbackup: read %s: %w", staging, err)
	}
	if !info.IsDir() {
		return false, fmt.Errorf("serverbackup: %s is not a folder", staging)
	}
	if !exists(filepath.Join(staging, readyFile)) {
		logger.Warn("removing an unfinished restore", "dir", staging)
		if err := os.RemoveAll(staging); err != nil {
			return false, fmt.Errorf("serverbackup: remove the unfinished restore %s: %w", staging, err)
		}
		return false, syncPath(dataDir)
	}

	aside, err := asideDir(dataDir, staging)
	if err != nil {
		return false, err
	}
	if err := step("aside"); err != nil {
		return false, err
	}

	if !exists(filepath.Join(staging, placeFile)) {
		if err := os.MkdirAll(aside, 0o700); err != nil {
			return false, fmt.Errorf("serverbackup: create %s: %w", aside, err)
		}
		for _, name := range replaced {
			from, to := filepath.Join(dataDir, name), filepath.Join(aside, name)
			if !exists(from) {
				continue
			}
			if exists(to) {
				return false, fmt.Errorf("serverbackup: %s and %s both exist: Orrby does not overwrite either", from, to)
			}
			if err := os.Rename(from, to); err != nil {
				return false, fmt.Errorf("serverbackup: move %s aside: %w", from, err)
			}
			if err := errors.Join(syncPath(aside), syncPath(dataDir)); err != nil {
				return false, fmt.Errorf("serverbackup: %w", err)
			}
			if err := step("aside " + name); err != nil {
				return false, err
			}
		}
		if err := writeFile(filepath.Join(staging, placeFile), strings.NewReader("")); err != nil {
			return false, fmt.Errorf("serverbackup: %w", err)
		}
		if err := syncPath(staging); err != nil {
			return false, fmt.Errorf("serverbackup: %w", err)
		}
		if err := step("place"); err != nil {
			return false, err
		}
	}

	for _, name := range placed {
		from, to := filepath.Join(staging, name), filepath.Join(dataDir, name)
		if !exists(from) {
			continue // placed before a stop
		}
		if err := os.Rename(from, to); err != nil {
			return false, fmt.Errorf("serverbackup: put %s in place: %w", name, err)
		}
		if err := errors.Join(syncPath(dataDir), syncPath(staging)); err != nil {
			return false, fmt.Errorf("serverbackup: %w", err)
		}
		if err := step("placed " + name); err != nil {
			return false, err
		}
	}
	// The pause of the off-site copy is owed from here on, even if this
	// start stops before the database is open: the mark outlives the
	// staging folder, and only the start that paused the copy removes it.
	if err := markPausePending(dataDir); err != nil {
		return false, err
	}
	if err := step("pause pending"); err != nil {
		return false, err
	}
	if err := os.RemoveAll(staging); err != nil {
		return false, fmt.Errorf("serverbackup: remove %s: %w", staging, err)
	}
	if err := syncPath(dataDir); err != nil {
		return false, fmt.Errorf("serverbackup: %w", err)
	}
	logger.Info("restore put in place", "previous_files", aside)
	return true, nil
}

// PausePendingFile is the mark, in the data folder, that a restore was put
// in place and the off-site copy it brings is not paused yet. Recover
// writes it before removing the staging folder; the start that paused the
// copy removes it (ClearPausePending). A start that stops in between (a
// failed migration, a stop of the process) leaves it, and the next start
// pauses the copy. The mark holds a random id of this restore: the pause
// records it in the database, so that a mark which cannot be removed does
// not pause the copy again at every start (PausePendingID).
const PausePendingFile = "restored-pause-pending"

// markPausePending writes PausePendingFile with a new id, flushed with its
// folder. A mark already there is replaced: one left by an earlier restore
// that could not remove it holds an id the restored database may already
// have recorded, and keeping it would skip the pause of this restore. A
// Recover stopped after this step and run again writes another id before
// any pause: the copy is still paused once. The id is written to a file
// aside and renamed over the mark: a stop leaves the old mark or the new
// one, never a half-written id. A mark that cannot be removed at all (an
// immutable file, another owner) cannot be renamed over either: the start
// then fails here, rather than going on without the pause, until the file
// is removed by hand (docs/backup-restore.md).
func markPausePending(dataDir string) error {
	path := filepath.Join(dataDir, PausePendingFile)
	tmp := path + ".new"
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Errorf("serverbackup: %w", err)
	}
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("serverbackup: %w", err)
	}
	if err := writeFile(tmp, strings.NewReader(hex.EncodeToString(raw[:])+"\n")); err != nil {
		return fmt.Errorf("serverbackup: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("serverbackup: %w", err)
	}
	if err := syncPath(dataDir); err != nil {
		return fmt.Errorf("serverbackup: %w", err)
	}
	return nil
}

// PausePending reports whether PausePendingFile is in dataDir.
func PausePending(dataDir string) (bool, error) {
	_, err := os.Lstat(filepath.Join(dataDir, PausePendingFile))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, fmt.Errorf("serverbackup: %w", err)
	}
}

// PausePendingID returns the id in PausePendingFile; pending is false when
// there is no mark. A mark with no id (a stop while it was written) gives
// an empty id.
func PausePendingID(dataDir string) (id string, pending bool, err error) {
	b, err := os.ReadFile(filepath.Join(dataDir, PausePendingFile)) //nolint:gosec // G304: a fixed name in the data folder
	switch {
	case err == nil:
		return string(bytes.TrimSpace(b)), true, nil
	case errors.Is(err, fs.ErrNotExist):
		return "", false, nil
	default:
		return "", false, fmt.Errorf("serverbackup: %w", err)
	}
}

// ClearPausePending removes PausePendingFile, once the pause is committed.
func ClearPausePending(dataDir string) error {
	err := os.Remove(filepath.Join(dataDir, PausePendingFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("serverbackup: %w", err)
	}
	return syncPath(dataDir)
}

func step(name string) error {
	if recoverStep != nil {
		return recoverStep(name)
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// asideDir returns the folder the old files go to, named once (step 2) and
// read back from the staging folder after a stop.
func asideDir(dataDir, staging string) (string, error) {
	record := filepath.Join(staging, asideFile)
	b, err := os.ReadFile(record) //nolint:gosec // G304: a fixed name in the staging folder
	if err == nil {
		name := string(bytes.TrimSpace(b))
		if !strings.HasPrefix(name, "before-restore-") || name != filepath.Base(name) {
			return "", fmt.Errorf("serverbackup: %s names %q", record, name)
		}
		return filepath.Join(dataDir, "backups", name), nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("serverbackup: read %s: %w", record, err)
	}
	base := "before-restore-" + now().UTC().Format(nameStamp)
	name := base
	for n := 2; exists(filepath.Join(dataDir, "backups", name)); n++ {
		name = base + "-" + strconv.Itoa(n)
	}
	tmp := record + ".tmp"
	_ = os.Remove(tmp)
	if err := writeFile(tmp, strings.NewReader(name+"\n")); err != nil {
		return "", fmt.Errorf("serverbackup: %w", err)
	}
	if err := os.Rename(tmp, record); err != nil {
		return "", fmt.Errorf("serverbackup: %w", err)
	}
	if err := syncPath(staging); err != nil {
		return "", fmt.Errorf("serverbackup: %w", err)
	}
	return filepath.Join(dataDir, "backups", name), nil
}
