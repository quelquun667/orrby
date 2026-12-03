package secrets

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// keySize is the AES-256 key length.
const keySize = 32

// maxKeyFile bounds what is read of the key file: base64 of 32 bytes and a
// newline take 45 bytes.
const maxKeyFile = 1024

// tempMaxAge is the age past which a temporary key file left by a crashed
// start is removed. A younger one may belong to a start running now.
const tempMaxAge = time.Minute

// linkFile is os.Link; tests replace it to stand for a filesystem without
// hard links.
var linkFile = os.Link

// keyFileError says why an existing key file cannot be used. It never holds
// the file's content.
type keyFileError struct {
	reason LockReason
	detail string // what the file is, or the system error
}

func (e *keyFileError) Error() string {
	return fmt.Sprintf("secret key %s: %s", e.reason, e.detail)
}

// loadOrCreateKey reads the key at path, or creates it when the file does not
// exist. created reports whether this call wrote it. The caller decides
// whether creating a key is safe (no secret would be lost).
//
// A new key is written to a temporary file first, then hard-linked to path:
// the link fails if path exists, so an existing key is never replaced, and
// another process reading path never sees a half-written file. Two starts
// that cross both end up with the key of the one that linked first.
func loadOrCreateKey(path string, logger *slog.Logger) (key []byte, created bool, err error) {
	key, err = readKey(path, logger)
	if !errors.Is(err, fs.ErrNotExist) {
		return key, false, err
	}

	key, encoded, tmp, err := newKeyFile(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = os.Remove(tmp) }()

	if err := installKey(tmp, path, encoded); err != nil {
		if errors.Is(err, fs.ErrExist) {
			// Another start created it first: use that one.
			key, err = readKey(path, logger)
			return key, false, err
		}
		return nil, false, err
	}
	syncDir(filepath.Dir(path))
	return key, true, nil
}

// newKeyFile generates a key and writes it, encoded, to a new temporary file
// next to path (mode 0600, flushed to disk). The caller removes tmp.
func newKeyFile(path string) (key, encoded []byte, tmp string, err error) {
	key = make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return nil, nil, "", fmt.Errorf("generate the secret key: %w", err)
	}
	encoded = []byte(base64.StdEncoding.EncodeToString(key) + "\n")
	tmp = filepath.Join(filepath.Dir(path), tempPrefix(path)+rand.Text())
	if err := writeNew(tmp, encoded); err != nil {
		return nil, nil, "", err
	}
	return key, encoded, tmp, nil
}

// installKey makes path the key written in tmp, never replacing an existing
// file: it fails with an error matching fs.ErrExist if path exists. On a
// filesystem without hard links, it writes path itself.
func installKey(tmp, path string, encoded []byte) error {
	err := linkFile(tmp, path)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	return writeNew(path, encoded)
}

// latestSetAside returns the base name of the most recent key file that
// setAside left next to path, or "" if there is none.
func latestSetAside(path string) string {
	matches, _ := filepath.Glob(path + ".old-*")
	best, bestTime, bestN := "", "", 0
	for _, m := range matches {
		rest := strings.TrimPrefix(m, path+".old-")
		stamp, n := rest, 1
		if i := strings.IndexByte(rest, '-'); i >= 0 {
			stamp = rest[:i]
			v, err := strconv.Atoi(rest[i+1:])
			if err != nil {
				continue
			}
			n = v
		}
		if _, err := time.Parse("20060102T150405Z", stamp); err != nil {
			continue
		}
		if stamp > bestTime || (stamp == bestTime && n > bestN) {
			best, bestTime, bestN = filepath.Base(m), stamp, n
		}
	}
	return best
}

// tempPrefix starts the name of the temporary files that create path.
func tempPrefix(path string) string { return "." + filepath.Base(path) + ".tmp-" }

// removeStaleTemps removes the temporary key files a crashed start left next
// to path. Only regular files older than tempMaxAge go: a younger one may be
// a concurrent start's.
func removeStaleTemps(path string, logger *slog.Logger) {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	prefix := tempPrefix(path)
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), prefix) || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < tempMaxAge {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err == nil {
			logger.Info("removed a temporary secret key left by an interrupted start", "file", e.Name())
		}
	}
}

// writeNew creates path with mode 0600 (failing if it exists), writes data
// and flushes it to disk. A failed write leaves no file behind.
func writeNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- in the data directory
	if err != nil {
		return fmt.Errorf("create the secret key: %w", err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("write the secret key %s: %w", path, err)
	}
	return nil
}

// syncDir flushes a directory entry to disk, best effort.
func syncDir(dir string) {
	d, err := os.Open(dir) // #nosec G304 -- the data directory, from the configuration
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

// readKey reads and decodes the key at path. A missing file gives an error
// matching fs.ErrNotExist; a file that cannot be used gives a *keyFileError.
// Neither contains the file's content. A file other users can read is only
// warned about.
//
// The file is opened without following a symbolic link and without blocking
// on a named pipe, and must be a regular file.
func readKey(path string, logger *slog.Logger) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) // #nosec G304 -- the key path comes from the configuration
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		return nil, err
	case errors.Is(err, syscall.ELOOP):
		return nil, &keyFileError{reason: ReasonKeyNotRegular, detail: "a symbolic link"}
	case errors.Is(err, fs.ErrPermission):
		return nil, &keyFileError{reason: ReasonKeyUnreadable, detail: "permission denied"}
	default:
		return nil, &keyFileError{reason: ReasonKeyUnreadable, detail: sysError(err)}
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, &keyFileError{reason: ReasonKeyUnreadable, detail: sysError(err)}
	}
	if !info.Mode().IsRegular() {
		return nil, &keyFileError{reason: ReasonKeyNotRegular, detail: fileKind(info.Mode())}
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		logger.Warn("the secret key can be read by other users: restrict it with chmod 600",
			"path", path, "mode", fmt.Sprintf("%#o", perm))
	}

	raw, err := io.ReadAll(io.LimitReader(f, maxKeyFile+1))
	if err != nil {
		return nil, &keyFileError{reason: ReasonKeyUnreadable, detail: sysError(err)}
	}
	if key, ok := decodeKey(raw); ok {
		return key, nil
	}
	return nil, &keyFileError{reason: ReasonKeyInvalid,
		detail: fmt.Sprintf("it must hold %d bytes in base64", keySize)}
}

// decodeKey accepts base64 with or without its final "=", and surrounding
// spaces and line breaks.
func decodeKey(raw []byte) ([]byte, bool) {
	if len(raw) > maxKeyFile {
		return nil, false
	}
	text := strings.TrimSpace(string(raw))
	key, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		key, err = base64.RawStdEncoding.DecodeString(text)
	}
	return key, err == nil && len(key) == keySize
}

// fileKind names what a non-regular file is, for the log.
func fileKind(m fs.FileMode) string {
	switch {
	case m.IsDir():
		return "a directory"
	case m&fs.ModeNamedPipe != 0:
		return "a named pipe"
	case m&fs.ModeSocket != 0:
		return "a socket"
	case m&fs.ModeDevice != 0:
		return "a device"
	default:
		return "not a regular file"
	}
}

// sysError is the system error without the path os adds to it.
func sysError(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// setAside renames the key file at path to path.old-<UTC time>, never over
// an existing file. It returns the new name.
func setAside(path string, now time.Time) (string, error) {
	base := path + ".old-" + now.UTC().Format("20060102T150405Z")
	target := base
	for i := 2; ; i++ {
		if _, err := os.Lstat(target); errors.Is(err, fs.ErrNotExist) {
			break
		}
		target = fmt.Sprintf("%s-%d", base, i)
	}
	if err := os.Rename(path, target); err != nil {
		return "", fmt.Errorf("set the secret key aside: %w", err)
	}
	syncDir(filepath.Dir(path))
	return target, nil
}
