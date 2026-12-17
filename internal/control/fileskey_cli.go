package control

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/quelquun667/orrby/internal/api"
)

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
	var r io.Reader = stdin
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
