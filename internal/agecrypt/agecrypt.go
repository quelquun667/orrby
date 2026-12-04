// Package agecrypt encrypts and decrypts files with a passphrase, in the
// age format (https://age-encryption.org, scrypt recipient), as a stream:
// the archive of all one's data (GET and POST /account/export) and its
// import. A file it writes opens with `age -d`, and it opens the files that
// `age -p` writes with the default work factor.
package agecrypt

import (
	"bufio"
	"bytes"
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
)

// IsAge reports whether prefix, the first bytes of a file, are those of an
// age file (at least len(Magic) bytes are needed).
func IsAge(prefix []byte) bool {
	return bytes.HasPrefix(prefix, []byte(Magic))
}

// Encrypt returns a writer that encrypts what is written to it into dst,
// with passphrase; Close writes the last chunk and must be called. The
// key is derived (scrypt) and the header written before it returns.
func Encrypt(dst io.Writer, passphrase string) (io.WriteCloser, error) {
	r, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return nil, err
	}
	r.SetWorkFactor(workFactor)
	return age.Encrypt(dst, r)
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
// must then be thrown away.
func Decrypt(src io.Reader, passphrase string) (io.Reader, error) {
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
	return age.Decrypt(br, identity{inner})
}

// identity is a scrypt identity that only takes a header with one scrypt
// stanza within MaxWorkFactor, and tells a wrong passphrase apart.
type identity struct{ inner *age.ScryptIdentity }

func (i identity) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	if err := checkStanzas(stanzas, MaxWorkFactor); err != nil {
		return nil, err
	}
	key, err := i.inner.Unwrap(stanzas)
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
