package filecrypt

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"filippo.io/age"
	"golang.org/x/crypto/chacha20poly1305"
)

// Keyring holds the files keys, by id. Its zero value (and a nil *Keyring)
// is locked: the secrets store could not be read. A Keyring is never
// changed once made: share it freely.
type Keyring struct {
	keys    map[string][]byte
	current string
	open    bool
}

// NewKeyring makes an open keyring. Each key is 32 bytes, filed under
// KeyID(key). With exactly one key, it is the current one (the key that
// seals new objects); with none or several, there is no current key and
// the ring only reads.
func NewKeyring(keys map[string][]byte) (*Keyring, error) {
	r := &Keyring{keys: make(map[string][]byte, len(keys)), open: true}
	for id, k := range keys {
		if len(k) != filesKeySize {
			return nil, fmt.Errorf("filecrypt: key %s: not %d bytes", id, filesKeySize)
		}
		if KeyID(k) != id {
			return nil, fmt.Errorf("filecrypt: key filed under %s has another id", id)
		}
		r.keys[id] = append([]byte(nil), k...)
	}
	if len(r.keys) == 1 {
		for id := range r.keys {
			r.current = id
		}
	}
	return r, nil
}

// KeyID is the id of a files key: hex(SHA-256("orrby-files-key-id\x00" ‖
// key))[:16]. It is a fingerprint, safe to show anywhere.
func KeyID(key []byte) string {
	h := sha256.New()
	h.Write([]byte("orrby-files-key-id\x00"))
	h.Write(key)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// Current is the key that seals new objects.
func (r *Keyring) Current() (id string, ok bool) {
	if !r.locked() && r.current != "" {
		return r.current, true
	}
	return "", false
}

func (r *Keyring) locked() bool { return r == nil || !r.open }

// key is the files key of an id.
func (r *Keyring) key(id string) ([]byte, bool) {
	if r.locked() {
		return nil, false
	}
	k, ok := r.keys[id]
	return k, ok
}

// describe names the ring without any key: its state and the ids.
func (r *Keyring) describe() string {
	if r.locked() {
		return "filecrypt.Keyring{locked}"
	}
	ids := make([]string, 0, len(r.keys))
	for id := range r.keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return "filecrypt.Keyring{ids: [" + strings.Join(ids, " ") + "], current: " + r.current + "}"
}

// String, GoString, Format and LogValue never show a key (R2). Value
// receivers: a Keyring copied by value is covered too.
func (r Keyring) String() string             { return r.describe() }
func (r Keyring) GoString() string           { return r.describe() }
func (r Keyring) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(r.describe())) }
func (r Keyring) LogValue() slog.Value       { return slog.StringValue(r.describe()) }

// Identity unwraps the "orrby-files" stanza of an object with the ring's
// keys: for age.Decrypt, age.DecryptReaderAt and age.DecryptHeader.
func Identity(ring *Keyring) age.Identity { return identity{ring} }

// Recipient wraps a file key under the ring's current key, with a fresh
// salt: for age.Encrypt (tests, tools).
func Recipient(ring *Keyring) age.Recipient { return recipient{ring} }

type identity struct{ ring *Keyring }

func (i identity) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	for _, s := range stanzas {
		if s.Type != stanzaType {
			continue
		}
		id, salt, ok := parseArgs(s.Args)
		if !ok || len(s.Body) != fileKeySize+tagSize {
			return nil, ErrDamaged
		}
		if i.ring.locked() {
			return nil, ErrKeyLocked
		}
		k, ok := i.ring.key(id)
		if !ok {
			return nil, ErrUnknownKey
		}
		fileKey, err := unwrapFileKey(k, salt, s.Body)
		if err != nil {
			return nil, ErrDamaged
		}
		return fileKey, nil
	}
	return nil, age.ErrIncorrectIdentity
}

type recipient struct{ ring *Keyring }

func (r recipient) Wrap(fileKey []byte) ([]*age.Stanza, error) {
	id, ok := r.ring.Current()
	if !ok {
		return nil, ErrKeyLocked
	}
	if len(fileKey) != fileKeySize {
		return nil, errors.New("filecrypt: file key of the wrong size")
	}
	salt := make([]byte, saltSize)
	if _, err := cryptoRand.Read(salt); err != nil {
		return nil, err
	}
	k, _ := r.ring.key(id)
	body, err := wrapFileKey(k, salt, fileKey)
	if err != nil {
		return nil, err
	}
	return []*age.Stanza{{Type: stanzaType, Args: []string{stanzaVersion, id, b64.EncodeToString(salt)}, Body: body}}, nil
}

func wrapFileKey(filesKey, salt, fileKey []byte) ([]byte, error) {
	aead, err := chacha20poly1305.New(wrapKey(filesKey, salt))
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, make([]byte, chacha20poly1305.NonceSize), fileKey, nil), nil
}

func unwrapFileKey(filesKey, salt, body []byte) ([]byte, error) {
	aead, err := chacha20poly1305.New(wrapKey(filesKey, salt))
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, make([]byte, chacha20poly1305.NonceSize), body, nil)
}

// parseArgs checks the stanza's arguments: version 1, a 16-character
// lowercase hex id, a 22-character salt that decodes to 16 bytes.
func parseArgs(args []string) (id string, salt []byte, ok bool) {
	if len(args) != 3 || args[0] != stanzaVersion || !validID(args[1]) || len(args[2]) != 22 {
		return "", nil, false
	}
	salt, err := b64.Strict().DecodeString(args[2])
	if err != nil || len(salt) != saltSize {
		return "", nil, false
	}
	return args[1], salt, true
}

func validID(id string) bool {
	if len(id) != 16 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
