package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/serverbackup"
)

// Backuper is the Admin that answers OpBackup: the API server's
// BackupToFile (one backup at a time on the server, whoever asks).
type Backuper interface {
	BackupToFile(ctx context.Context, path, passphrase string, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error)
	// BackupToFileOpen writes it without a passphrase (--no-passphrase).
	BackupToFileOpen(ctx context.Context, path string, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error)
}

// The codes of OpBackup's refusals.
const (
	CodeBackupRunning = "backup_running"
	CodeBackupNoSpace = "backup_no_space"
	CodeBackupPath    = "backup_path"
	CodeBackupStorage = "storage_unavailable"
	CodeBackupFailed  = "backup_failed"
)

// backupProgressEvery bounds the progress lines sent: one a second at
// most, plus each change of step.
const backupProgressEvery = time.Second

// serveBackup answers OpBackup on c: progress lines while the server
// writes the backup, then its end or its error. It does not take the
// socket's one-command lock (the API server allows one backup at a time):
// the other commands still answer during a long backup. The backup stops
// when the command goes away (a line cannot be written) or Orrby stops.
func (s *Server) serveBackup(c *net.UnixConn, actor string, req Request) {
	b, ok := s.o.Admin.(Backuper)
	if !ok {
		s.answer(c, Response{Error: &Error{Code: CodeBadRequest, Message: "backup is not available"}})
		return
	}
	if req.ID != "" || req.Erase || req.Confirm != "" || len(req.Config) > 0 || req.User != "" || req.Out == "" ||
		(req.NoPassphrase && req.Passphrase != "") {
		s.answer(c, Response{Error: &Error{Code: CodeBadRequest, Message: "backup takes a file and a passphrase only"}})
		return
	}
	ctx, cancel := context.WithCancel(s.longCtx)
	defer cancel()
	var (
		mu       sync.Mutex
		lastStep string
		lastAt   time.Time
		gone     bool
	)
	progress := func(p serverbackup.Progress) {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if gone || (p.Step == lastStep && now.Sub(lastAt) < backupProgressEvery) {
			return
		}
		lastStep, lastAt = p.Step, now
		if !s.write(c, Response{Progress: &p}) {
			gone = true
			cancel()
		}
	}
	s.o.Logger.Info("control socket: backup of the server", "by", actor)
	var (
		m   serverbackup.Manifest
		end serverbackup.End
		err error
	)
	if req.NoPassphrase {
		s.o.Logger.Warn("control socket: the backup is written without a passphrase", "by", actor)
		m, end, err = b.BackupToFileOpen(ctx, req.Out, progress)
	} else {
		m, end, err = b.BackupToFile(ctx, req.Out, req.Passphrase, progress)
	}
	mu.Lock()
	defer mu.Unlock()
	if gone {
		s.o.Logger.Warn("control socket: backup stopped, the command went away", "by", actor)
		return
	}
	if err != nil {
		s.answer(c, Response{Error: backupError(err)})
		if errors.Is(err, api.ErrBackupRunning) || errors.Is(err, api.ErrBackupPath) {
			return
		}
		s.o.Logger.Warn("control socket: backup failed", "by", actor, "error", err.Error())
		return
	}
	s.answer(c, Response{BackupManifest: &m, BackupEnd: &end})
}

// backupError is the refusal of err.
func backupError(err error) *Error {
	var left *api.BackupTmpLeftError
	switch {
	case errors.As(err, &left):
		return &Error{Code: CodeBackupPath, Message: fmt.Sprintf(
			"%s is left by a backup that was stopped on the way. Remove it (rm %s), then run again: orrby backup --out %s",
			left.Tmp, shellQuote(left.Tmp), shellQuote(left.Out))}
	case errors.Is(err, api.ErrStorageMoveRunning):
		return &Error{Code: CodeStorageMoveRunning, Message: "a storage move is running: no backup until it switched or was cancelled"}
	case errors.Is(err, api.ErrBackupRunning):
		return &Error{Code: CodeBackupRunning, Message: "a backup of the server is already being made: try again once it is done"}
	case errors.Is(err, api.ErrBackupNoSpace):
		return &Error{Code: CodeBackupNoSpace, Message: "there is not enough free space for the backup"}
	case errors.Is(err, api.ErrBackupPath):
		return &Error{Code: CodeBackupPath, Message: "give the absolute path of a new file, in a folder that exists and that Orrby can write to"}
	case errors.Is(err, api.ErrBackupStorage):
		return &Error{Code: CodeBackupStorage, Message: "the storage of the files does not answer"}
	case errors.Is(err, context.Canceled):
		return &Error{Code: CodeBackupFailed, Message: "Orrby is stopping: the backup was not finished, nothing was kept"}
	case errors.Is(err, api.ErrBackupPassphrase):
		return &Error{Code: "passphrase_too_short", Message: "the passphrase must have at least 12 characters, as plain text"}
	default:
		return &Error{Code: CodeBackupFailed, Message: "the backup failed (see the server log); nothing was kept"}
	}
}

// shellQuote is path as it can be pasted in a shell: as it is when it
// holds only plain characters, else between single quotes.
func shellQuote(path string) string {
	if path != "" && strings.Trim(path, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-+=:,@") == "" {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

// write sends one line of an answer: false when it could not.
func (s *Server) write(c *net.UnixConn, r Response) bool {
	r.V, r.Lang = Version, s.o.Lang
	_ = c.SetWriteDeadline(time.Now().Add(writeWait))
	return json.NewEncoder(c).Encode(r) == nil //nolint:gosec // G117: the temporary password of a reset, for the local socket only
}
