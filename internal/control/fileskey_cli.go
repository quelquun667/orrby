package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"

	"filippo.io/age"

	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/filecrypt"
)

// opFilesKeyDecrypt is `orrby files-key decrypt`: offline, never sent.
const opFilesKeyDecrypt = "files_key_decrypt"

// maxRecoveryFile bounds the recovery key file read: the file RecoveryFile
// writes is under 1 KiB.
const maxRecoveryFile = 64 << 10

// filesKeyError is the answer to a refusal around the files key; nil for
// any other error. The messages name no key.
func filesKeyError(err error) *Error {
	switch {
	case errors.Is(err, api.ErrFilesEncrypted):
		return &Error{Code: CodeFilesEncrypted, Message: "files are encrypted: give their recovery key, nothing was erased"}
	case errors.Is(err, api.ErrRecoveryKeyInvalid):
		return &Error{Code: CodeRecoveryKeyInvalid, Message: "not a recovery key, or mistyped: nothing was changed"}
	case errors.Is(err, api.ErrRecoveryKeyMismatch):
		return &Error{Code: CodeRecoveryKeyMismatch, Message: "the recovery key is not the files key in use: nothing was changed"}
	}
	return nil
}

// readRecoveryFile reads a recovery key file (path, or - for stdin), at
// most maxRecoveryFile bytes. The error names the file, never its text.
func readRecoveryFile(path string, stdin io.Reader) (string, error) {
	r := stdin
	if path != "-" {
		f, err := os.Open(path) //nolint:gosec // G304: the administrator's own file
		if err != nil {
			return "", err
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	b, err := io.ReadAll(io.LimitReader(r, maxRecoveryFile+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxRecoveryFile {
		return "", fmt.Errorf("over %d bytes: not a recovery key file", maxRecoveryFile)
	}
	return string(b), nil
}

// FilesKeyAdmin is the Admin that answers OpFilesKeyExport and
// OpFilesKeyImport: the API server's.
type FilesKeyAdmin interface {
	FilesKeyID(ctx context.Context) (string, error)
	ExportFilesKey(ctx context.Context, actor string) (id string, file []byte, err error)
	ImportFilesKey(ctx context.Context, actor string, key []byte) (string, error)
}

// The refusals of the files-key commands (besides CodeRecoveryKey*).
const (
	// CodeFilesKeyNone: no files key was made.
	CodeFilesKeyNone = "files_key_none"
	// CodeFilesKeyLocked: the secrets store is locked (secret.key lost).
	CodeFilesKeyLocked = "files_key_locked"
)

// filesKeyOp answers OpFilesKeyExport and OpFilesKeyImport. An import is
// decoded and its id compared with the key in use here, before the server
// is asked to store it.
func (s *Server) filesKeyOp(ctx context.Context, actor string, req Request) Response {
	fk, ok := s.o.Admin.(FilesKeyAdmin)
	if !ok {
		return Response{Error: &Error{Code: CodeBadRequest, Message: "files-key is not available"}}
	}
	if req.ID != "" || req.User != "" || req.Erase || req.Confirm != "" || len(req.Config) > 0 ||
		(req.Op == OpFilesKeyImport) != (req.RecoveryKey != "") {
		return Response{Error: &Error{Code: CodeBadRequest, Message: req.Op + ": wrong request"}}
	}
	var (
		id   string
		file []byte
		err  error
	)
	if req.Op == OpFilesKeyExport {
		id, file, err = fk.ExportFilesKey(ctx, actor)
	} else {
		var key []byte
		if key, err = filecrypt.DecodeRecovery(req.RecoveryKey); err != nil {
			return Response{Error: filesKeyError(api.ErrRecoveryKeyInvalid)}
		}
		var cur string
		if cur, err = fk.FilesKeyID(ctx); err == nil {
			if cur == "" || filecrypt.KeyID(key) != cur {
				return Response{Error: filesKeyError(api.ErrRecoveryKeyMismatch)}
			}
			id, err = fk.ImportFilesKey(ctx, actor, key)
		}
	}
	switch {
	case err == nil:
		return Response{KeyID: id, FilesKey: string(file)}
	case filesKeyError(err) != nil:
		return Response{Error: filesKeyError(err)}
	case errors.Is(err, api.ErrFilesKeyNone):
		return Response{Error: &Error{Code: CodeFilesKeyNone, Message: "no files key was made"}}
	case errors.Is(err, api.ErrFilesKeyLocked):
		return Response{Error: &Error{Code: CodeFilesKeyLocked, Message: "the secrets store is locked"}}
	default:
		s.o.Logger.Error("control socket: "+req.Op, "by", actor, "error", err.Error())
		return Response{Error: &Error{Code: CodeInternal, Message: "the files key could not be read or stored (see the server log)"}}
	}
}

// parseFilesKey parses `orrby files-key export --out <file>|-`,
// `import --in <file>` and `decrypt --key <file> --in <object> --out
// <file>|-`.
func parseFilesKey(args []string) (command, error) {
	var c command
	if len(args) == 0 {
		return c, usageError{key: "files_key_usage"}
	}
	flags := map[string]*string{}
	switch args[0] {
	case "export":
		c.op, flags["--out"] = OpFilesKeyExport, &c.out
	case "import":
		c.op, flags["--in"] = OpFilesKeyImport, &c.in
	case "decrypt":
		c.op, flags["--key"], flags["--in"], flags["--out"] = opFilesKeyDecrypt, &c.keyFile, &c.in, &c.out
	default:
		return c, usageError{key: "files_key_usage"}
	}
	for i := 1; i < len(args); i++ {
		name, value, hasValue := strings.Cut(args[i], "=")
		dst, ok := flags[name]
		if !ok || *dst != "" {
			return c, usageError{key: "files_key_usage"}
		}
		if !hasValue {
			if i+1 >= len(args) {
				return c, usageError{key: "files_key_usage"}
			}
			i++
			value = args[i] //nolint:gosec // G602: i < len(args), checked by the loop
		}
		if value == "" {
			return c, usageError{key: "files_key_usage"}
		}
		*dst = value
	}
	for _, dst := range flags {
		if *dst == "" {
			return c, usageError{key: "files_key_usage"}
		}
	}
	return c, nil
}

// runFilesKeyCommand runs orrby files-key export or import on the running
// Orrby.
func runFilesKeyCommand(c command, path string, env Env, lang string) int {
	req := Request{V: Version, Op: c.op}
	if c.op == OpFilesKeyExport && c.out != "-" {
		// Refused before the server notes the key as given out.
		if _, err := os.Lstat(c.out); !errors.Is(err, os.ErrNotExist) {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "file_exists", c.out))
			return ExitFailed
		}
	}
	if c.op == OpFilesKeyImport {
		text, err := readRecoveryFile(c.in, env.Stdin)
		if err != nil {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "recovery_key_unreadable", c.in, err))
			return ExitFailed
		}
		req.RecoveryKey = text
	}
	resp, code := call(path, req, env, lang)
	if code == ExitNotRunning {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "not_running", path))
	}
	if code != ExitOK {
		return code
	}
	if c.op == OpFilesKeyImport {
		_, _ = fmt.Fprintln(env.Stdout, msg(resp.Lang, "files_key_imported", resp.KeyID))
		return ExitOK
	}
	if c.out == "-" {
		// The standard output is the file: the message goes to the errors.
		if _, err := io.WriteString(env.Stdout, resp.FilesKey); err != nil {
			_, _ = fmt.Fprintln(env.Stderr, msg(resp.Lang, "write_failed", "-", err))
			return ExitFailed
		}
		_, _ = fmt.Fprintln(env.Stderr, msg(resp.Lang, "files_key_exported", resp.KeyID, "-"))
		return ExitOK
	}
	if err := writeNew(c.out, []byte(resp.FilesKey)); err != nil {
		_, _ = fmt.Fprintln(env.Stderr, msg(resp.Lang, "write_failed", c.out, err))
		return ExitFailed
	}
	_, _ = fmt.Fprintln(env.Stdout, msg(resp.Lang, "files_key_exported", resp.KeyID, c.out))
	return ExitOK
}

// writeNew writes b to a new file path, mode 0600 (refused if it exists);
// the file is removed if the write fails.
func writeNew(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: the administrator's own path
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

// decryptFilesKey runs `orrby files-key decrypt`, offline (no server, no
// database): the object (--in, - for stdin) is decrypted with the recovery
// key (--key) into <out>.part, renamed to <out> only once the whole object
// read and authenticated; a failure removes <out>.part, so no half-written
// file is ever left under <out>. --out - writes to the standard output,
// where a failure at the end leaves what was already written: exit 1 says
// so.
func decryptFilesKey(c command, env Env, lang string) int {
	if c.keyFile == "-" && c.in == "-" {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "bad_usage", msg(lang, "files_key_usage")))
		return ExitUsage
	}
	text, err := readRecoveryFile(c.keyFile, env.Stdin)
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "recovery_key_unreadable", c.keyFile, err))
		return ExitFailed
	}
	key, err := filecrypt.DecodeRecovery(text)
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "recovery_key_invalid"))
		return ExitFailed
	}
	ring, err := filecrypt.NewKeyring(map[string][]byte{filecrypt.KeyID(key): key})
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "recovery_key_invalid"))
		return ExitFailed
	}
	if c.out != "-" {
		if _, err := os.Lstat(c.out); !errors.Is(err, os.ErrNotExist) {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "file_exists", c.out))
			return ExitFailed
		}
	}
	in := env.Stdin
	if c.in != "-" {
		f, err := os.Open(c.in) //nolint:gosec // G304: the administrator's own file
		if err != nil {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "read_failed", c.in, err))
			return ExitFailed
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	plain, err := age.Decrypt(in, filecrypt.Identity(ring))
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "decrypt_failed"))
		return ExitFailed
	}
	if c.out == "-" {
		if _, err := io.Copy(env.Stdout, plain); err != nil {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "decrypt_failed_stdout"))
			return ExitFailed
		}
		return ExitOK
	}
	if err := writeThenRename(c.out, plain); err != nil {
		if errors.Is(err, errDecrypt) {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "decrypt_failed"))
		} else {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "write_failed", c.out, err))
		}
		return ExitFailed
	}
	return ExitOK
}

// errDecrypt marks a failure of the object's reading (damaged, or another
// key) in writeThenRename.
var errDecrypt = errors.New("the object could not be decrypted")

// writeThenRename copies r into the new file <path>.part (0600), then
// links it as path, which must not exist; <path>.part is removed whatever
// happens.
func writeThenRename(path string, r io.Reader) error {
	part := path + ".part"
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: the administrator's own path
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(part) }()
	_, err = io.Copy(f, readErr{r})
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return publishPart(part, path)
}

// linkFile and renameNoReplace are os.Link and renameat2(RENAME_NOREPLACE);
// a test puts a disk without hard links in their place.
var (
	linkFile        = os.Link
	renameNoReplace = renameNoReplaceOS
)

// publishPart gives the finished part its name, path, never replacing a
// file there. A link first: a file put at path meanwhile is never
// replaced. A disk without hard links (vfat or exFAT on a USB key, some
// SMB or FUSE shares: the rescue case, C4 of the 1.12.0 review) refuses
// the link, so the decrypted part is renamed instead of thrown away: by
// renameat2(RENAME_NOREPLACE) where the kernel and the file system have
// it, else by a rename once path is seen absent.
func publishPart(part, path string) error {
	err := linkFile(part, path)
	if err == nil || !noHardLinks(err) {
		return err
	}
	err = renameNoReplace(part, path)
	if err == nil || !noHardLinks(err) {
		return err
	}
	switch _, err := os.Lstat(path); {
	case err == nil:
		return &os.LinkError{Op: "rename", Old: part, New: path, Err: fs.ErrExist}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	return os.Rename(part, path)
}

// noHardLinks reports an error that says the file system cannot do the
// operation (EPERM is what vfat and exFAT give for a link), not that path
// exists or that the disk failed.
func noHardLinks(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) ||
		errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EINVAL) || errors.Is(err, errors.ErrUnsupported)
}

// readErr wraps the errors of the object's reading in errDecrypt (the
// writes' errors stay as they are).
type readErr struct{ r io.Reader }

func (e readErr) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = fmt.Errorf("%w: %w", errDecrypt, err)
	}
	return n, err
}
