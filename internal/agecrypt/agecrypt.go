// Package agecrypt encrypts and decrypts files with a passphrase, in the
// age format (https://age-encryption.org, scrypt recipient), as a stream:
// the archive of all one's data (GET and POST /account/export) and its
// import. A file it writes opens with `age -d`, and it opens the files that
// `age -p` writes with the default work factor.
package agecrypt

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"

	"filippo.io/age"
)

// Magic is how every age file in the binary format starts.
const Magic = "age-encryption.org/v1\n"

// WorkFactor is the scrypt work factor (log2 of N) of the files this
// package writes: age's own default, about 1 s and 256 MiB of memory.
const WorkFactor = 18

// MaxWorkFactor is the largest work factor a file may ask for to be opened.
// scrypt takes 128*8*2^logN bytes of memory: 256 MiB at 18, 4 GiB at age's
// own bound (22), which would let one uploaded file take the server's
// memory. 18 is what both Orrby and `age -p` write.
const MaxWorkFactor = WorkFactor

var (
	// ErrNotAge: the stream does not start as an age file.
	ErrNotAge = errors.New("agecrypt: not an age file")
	// ErrNotPassphrase: an age file encrypted for keys, not (or not only)
	// with a passphrase.
	ErrNotPassphrase = errors.New("agecrypt: the file is not encrypted with a passphrase")
	// ErrWorkFactor: the file asks for more scrypt work than MaxWorkFactor.
	ErrWorkFactor = errors.New("agecrypt: the file's scrypt work factor is too large")
	// ErrWrongPassphrase: the passphrase does not open the file.
	ErrWrongPassphrase = errors.New("agecrypt: wrong passphrase")
	// ErrBusy: TryEncrypt found another key being derived; nothing was
	// written. Try again in a moment (one derivation takes about a second).
	ErrBusy = errors.New("agecrypt: another passphrase is being worked on")
)

// keyLock lets one scrypt run at a time in the whole process, for Encrypt
// and Decrypt alike: one takes about 256 MiB of memory at WorkFactor, and
// a small server must not run several. It is held only while a key is
// derived, never while a stream is read or written.
var keyLock = make(chan struct{}, 1)

// lockFunc takes keyLock, or says why not; release gives it back.
type lockFunc func() (release func(), err error)

func unlockKey() { <-keyLock }

// waitLock waits for keyLock, without limit (Encrypt, Decrypt).
func waitLock() (func(), error) {
	keyLock <- struct{}{}
	return unlockKey, nil
}

// tryLock takes keyLock only if it is free, else ErrBusy (TryEncrypt).
func tryLock() (func(), error) {
	select {
	case keyLock <- struct{}{}:
		return unlockKey, nil
	default:
		return nil, ErrBusy
	}
}

// ctxLock waits for keyLock until ctx is done (DecryptContext).
func ctxLock(ctx context.Context) lockFunc {
	return func() (func(), error) {
		select {
		case keyLock <- struct{}{}:
			return unlockKey, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// HoldKeyLockForTests takes the lock as a derivation would, until release
// is called: the busy path of a caller. Tests only.
func HoldKeyLockForTests() (release func()) {
	keyLock <- struct{}{}
	return unlockKey
}

// testHookDerive, when a test sets it, is called with true once keyLock is
// held and a key is about to be derived, and with false when it is done.
var testHookDerive func(start bool)

// derive runs f, a key derivation, holding keyLock taken by lock.
func derive[T any](lock lockFunc, f func() (T, error)) (T, error) {
	release, err := lock()
	if err != nil {
		var zero T
		return zero, err
	}
	defer release()
	if testHookDerive != nil {
		testHookDerive(true)
		defer testHookDerive(false)
	}
	return f()
}

// IsAge reports whether prefix, the first bytes of a file, are those of an
// age file (at least len(Magic) bytes are needed).
func IsAge(prefix []byte) bool {
	return bytes.HasPrefix(prefix, []byte(Magic))
}

// Encrypt returns a writer that encrypts what is written to it into dst,
// with passphrase; Close writes the last chunk and must be called. The
// key is derived (scrypt), after waiting for any other derivation of the
// process to end, and the header written before it returns.
func Encrypt(dst io.Writer, passphrase string) (io.WriteCloser, error) {
	return encryptWith(dst, passphrase, waitLock)
}

// TryEncrypt is Encrypt, but if another key is being derived it returns
// ErrBusy at once, before writing anything to dst: for a request, which
// can still answer "try again".
func TryEncrypt(dst io.Writer, passphrase string) (io.WriteCloser, error) {
	return encryptWith(dst, passphrase, tryLock)
}

func encryptWith(dst io.Writer, passphrase string, lock lockFunc) (io.WriteCloser, error) {
	r, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return nil, err
	}
	r.SetWorkFactor(workFactor)
	w, err := age.Encrypt(dst, recipient{inner: r, lock: lock})
	if errors.Is(err, ErrBusy) {
		return nil, ErrBusy
	}
	return w, err
}

// recipient is a scrypt recipient that derives its key under keyLock.
type recipient struct {
	inner *age.ScryptRecipient
	lock  lockFunc
}

func (r recipient) Wrap(fileKey []byte) ([]*age.Stanza, error) {
	s, _, err := r.WrapWithLabels(fileKey)
	return s, err
}

// WrapWithLabels keeps the scrypt recipient's label, which forbids mixing
// it with any other recipient.
func (r recipient) WrapWithLabels(fileKey []byte) ([]*age.Stanza, []string, error) {
	type wrapped struct {
		stanzas []*age.Stanza
		labels  []string
	}
	got, err := derive(r.lock, func() (wrapped, error) {
		s, labels, err := r.inner.WrapWithLabels(fileKey)
		return wrapped{s, labels}, err
	})
	return got.stanzas, got.labels, err
}

// workFactor is the work factor Encrypt uses: WorkFactor, lowered by tests.
var workFactor = WorkFactor

// SetWorkFactorForTests makes Encrypt use logN until restore is called:
// WorkFactor takes a second and 256 MiB, many times more under the race
// detector. Tests only.
func SetWorkFactorForTests(logN int) (restore func()) {
	old := workFactor
	workFactor = logN
	return func() { workFactor = old }
}

// Decrypt returns a reader of the plain content of the age file src, opened
// with passphrase. The header is checked (ErrNotAge, ErrNotPassphrase,
// ErrWorkFactor) and the key derived before it returns (ErrWrongPassphrase).
// Reading the result fails on a damaged or cut stream: what it gave before
// must then be thrown away. It waits, without limit, for any other key
// derivation of the process to end: work in the background passes its
// context to DecryptContext instead.
func Decrypt(src io.Reader, passphrase string) (io.Reader, error) {
	return decryptWith(src, passphrase, waitLock)
}

// DecryptContext is Decrypt, but it stops waiting for another derivation
// when ctx is done, and then returns ctx.Err().
func DecryptContext(ctx context.Context, src io.Reader, passphrase string) (io.Reader, error) {
	return decryptWith(src, passphrase, ctxLock(ctx))
}

func decryptWith(src io.Reader, passphrase string, lock lockFunc) (io.Reader, error) {
	br := bufio.NewReader(src)
	head, err := br.Peek(len(Magic))
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if !IsAge(head) {
		return nil, ErrNotAge
	}
	inner, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return nil, err
	}
	inner.SetMaxWorkFactor(MaxWorkFactor)
	return age.Decrypt(br, identity{inner: inner, lock: lock})
}

// identity is a scrypt identity that only takes a header with one scrypt
// stanza within MaxWorkFactor, derives its key under keyLock, and tells a
// wrong passphrase apart.
type identity struct {
	inner *age.ScryptIdentity
	lock  lockFunc
}

func (i identity) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	if err := checkStanzas(stanzas, MaxWorkFactor); err != nil {
		return nil, err
	}
	key, err := derive(i.lock, func() ([]byte, error) { return i.inner.Unwrap(stanzas) })
	if errors.Is(err, age.ErrIncorrectIdentity) {
		return nil, ErrWrongPassphrase
	}
	return key, err
}

// checkStanzas reports why the recipients of a header are not one scrypt
// stanza whose work factor is at most maxLogN, or nil. Pure.
func checkStanzas(stanzas []*age.Stanza, maxLogN int) error {
	if len(stanzas) != 1 || stanzas[0].Type != "scrypt" {
		return ErrNotPassphrase
	}
	if len(stanzas[0].Args) != 2 {
		return fmt.Errorf("agecrypt: invalid scrypt stanza")
	}
	w := stanzas[0].Args[1]
	logN, err := strconv.Atoi(w)
	if err != nil || logN <= 0 || strconv.Itoa(logN) != w {
		return fmt.Errorf("agecrypt: invalid scrypt work factor %q", w)
	}
	if logN > maxLogN {
		return fmt.Errorf("%w: %d, at most %d", ErrWorkFactor, logN, maxLogN)
	}
	return nil
}
