package agecrypt

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"

	"filippo.io/age"
)

// Kind is how an age file of Orrby is protected.
type Kind int

const (
	// KindPassphrase: one scrypt recipient.
	KindPassphrase Kind = iota + 1
	// KindOpen: one orrby-open recipient, the file key in the clear.
	KindOpen
)

// OpenStanzaType is the recipient of a file without a passphrase (owner's
// decision, 2026-12-11): its one argument is openStanzaVersion and its body
// is the file key itself. Anyone with the file reads it; age still
// authenticates the header and every chunk, so a changed byte is never
// given out.
const OpenStanzaType = "orrby-open"

// openStanzaVersion is the only argument of an orrby-open recipient.
const openStanzaVersion = "1"

// fileKeySize is the size of an age file key, the body of an orrby-open
// recipient.
const fileKeySize = 16

// headerLimit bounds what HeaderKind reads: an Orrby header is under 200
// bytes.
const headerLimit = 4 << 10

// orrbyPrefix starts the type of every recipient Orrby defines.
const orrbyPrefix = "orrby-"

var (
	// ErrUnknownKind: one recipient of a type starting with "orrby-" that
	// this binary does not know (a newer Orrby's).
	ErrUnknownKind = errors.New("agecrypt: the file is protected in a way this version does not know")
	// ErrPassphraseNeeded: the file has a passphrase and none was given.
	ErrPassphraseNeeded = errors.New("agecrypt: the file needs its passphrase")
)

// KindOf says how a header with these recipients is protected. Pure.
//
//   - one "scrypt" recipient: KindPassphrase (its arguments are checked when
//     it is opened);
//   - one "orrby-open" recipient, argument "1", a body of 16 bytes: KindOpen;
//   - one recipient of another type starting with "orrby-": ErrUnknownKind;
//   - anything else, a malformed orrby-open included: ErrNotPassphrase.
func KindOf(stanzas []*age.Stanza) (Kind, error) {
	if len(stanzas) != 1 || stanzas[0] == nil {
		return 0, ErrNotPassphrase
	}
	s := stanzas[0]
	switch {
	case s.Type == "scrypt":
		return KindPassphrase, nil
	case s.Type == OpenStanzaType:
		if len(s.Args) != 1 || s.Args[0] != openStanzaVersion || len(s.Body) != fileKeySize {
			return 0, ErrNotPassphrase
		}
		return KindOpen, nil
	case strings.HasPrefix(s.Type, orrbyPrefix):
		return 0, ErrUnknownKind
	}
	return 0, ErrNotPassphrase
}

// EncryptOpen returns a writer that writes what is written to it into dst
// as an age file whose key is in its header (OpenStanzaType): no passphrase,
// no key derivation, never keyLock. Close writes the last chunk and must be
// called.
func EncryptOpen(dst io.Writer) (io.WriteCloser, error) {
	return age.Encrypt(dst, openRecipient{})
}

// openRecipient writes the file key in the clear.
type openRecipient struct{}

func (openRecipient) Wrap(fileKey []byte) ([]*age.Stanza, error) {
	return []*age.Stanza{{Type: OpenStanzaType, Args: []string{openStanzaVersion}, Body: bytes.Clone(fileKey)}}, nil
}

// DecryptAny returns a reader of the plain content of the age file src,
// whatever Orrby protection it has, and that protection. The kind is read
// from the parsed header (KindOf), never from the bytes alone:
//
//   - KindOpen: passphrase is ignored, keyLock is never taken;
//   - KindPassphrase: an empty passphrase gives ErrPassphraseNeeded before
//     any key is derived; else as DecryptContext (ErrWorkFactor,
//     ErrWrongPassphrase, ctx.Err() while waiting for keyLock).
//
// The header's MAC is checked with the key in every case before it returns.
// The kind is returned with an error whenever the header was read that far.
func DecryptAny(ctx context.Context, src io.Reader, passphrase string) (io.Reader, Kind, error) {
	br := bufio.NewReader(src)
	head, err := br.Peek(len(Magic))
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, err
	}
	if !IsAge(head) {
		return nil, 0, ErrNotAge
	}
	id := &anyIdentity{passphrase: passphrase, lock: ctxLock(ctx)}
	r, err := age.Decrypt(br, id)
	return r, id.kind, err
}

// anyIdentity opens both kinds of Orrby file.
type anyIdentity struct {
	passphrase string
	lock       lockFunc
	kind       Kind // set by Unwrap
}

func (i *anyIdentity) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	kind, err := KindOf(stanzas)
	if err != nil {
		return nil, err
	}
	i.kind = kind
	if kind == KindOpen {
		return bytes.Clone(stanzas[0].Body), nil
	}
	if i.passphrase == "" {
		return nil, ErrPassphraseNeeded
	}
	inner, err := age.NewScryptIdentity(i.passphrase)
	if err != nil {
		return nil, err
	}
	inner.SetMaxWorkFactor(MaxWorkFactor)
	return identity{inner: inner, lock: i.lock}.Unwrap(stanzas)
}

// errHeaderRead stops age.Decrypt once HeaderKind has the recipients.
var errHeaderRead = errors.New("agecrypt: header read")

// HeaderKind reads the protection of an age file from its header alone, at
// most 4 KiB, without checking its MAC nor deriving any key: for a list of
// files. Not an age file, or a header longer than that: ErrNotAge; a file
// cut inside its header: ErrNotAge wrapping io.ErrUnexpectedEOF. The other
// errors are KindOf's.
func HeaderKind(r io.Reader) (Kind, error) {
	buf := make([]byte, headerLimit)
	n, err := io.ReadFull(r, buf)
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
	case err != nil:
		return 0, err
	}
	buf = buf[:n]
	if !IsAge(buf) {
		if n < len(Magic) && strings.HasPrefix(Magic, string(buf)) {
			return 0, errors.Join(ErrNotAge, io.ErrUnexpectedEOF)
		}
		return 0, ErrNotAge
	}
	var kind Kind
	var kindErr error
	_, err = age.Decrypt(bytes.NewReader(buf), probe(func(stanzas []*age.Stanza) {
		kind, kindErr = KindOf(stanzas)
	}))
	switch {
	case errors.Is(err, errHeaderRead):
		return kind, kindErr
	case n < headerLimit && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)):
		return 0, errors.Join(ErrNotAge, io.ErrUnexpectedEOF)
	}
	return 0, ErrNotAge
}

// probe is an identity that hands the recipients to a function and stops.
type probe func([]*age.Stanza)

func (p probe) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	p(stanzas)
	return nil, errHeaderRead
}
