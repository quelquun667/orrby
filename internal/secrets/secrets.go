// Package secrets keeps Orrby's secrets (S3 keys, OIDC client secrets, LDAP
// passwords) encrypted in the database.
//
// The key is <data dir>/secret.key: 32 random bytes in base64, created with
// mode 0600 and never replaced. Each value is sealed with AES-256-GCM under a
// fresh random nonce, bound to its format version and name: a value copied
// under another name does not open.
//
// A key is created only when no secret would be lost: the secrets table is
// empty, or holds only the check value. A check value sealed under the
// reserved name _key_check tells, at start, whether the key still matches.
// When the key file is missing while secrets are stored, cannot be read, is
// malformed, or is not a regular file, or when it does not match the stored
// secrets, the store is locked: Orrby still starts, the key file is left as
// it is, Get and Put return an error matching ErrLocked, and LockReason says
// why. Reset leaves any locked state, at the cost of every secret.
//
// Names are lowercase and dotted. Callers use:
//
//	s3.<space>.<field>   credentials of an S3 storage space
//	addon.<id>.<field>   secrets of an add-on (OIDC, LDAP...)
//
// Names starting with "_" belong to the store itself.
//
// secret.key must be backed up with orrby.db: without it every secret has to
// be entered again.
package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
)

var (
	// ErrNotFound: no secret has this name.
	ErrNotFound = errors.New("secrets: not found")
	// ErrLocked: the store is locked (see LockReason); every error below
	// that locks it matches ErrLocked too.
	ErrLocked = errors.New("secrets: the store is locked")
	// ErrWrongKey: secret.key does not match the stored secrets.
	ErrWrongKey = fmt.Errorf("%w: the secret key does not match the stored secrets", ErrLocked)
	// ErrKeyUnavailable: secret.key is missing while secrets are stored, or
	// cannot be used (unreadable, malformed, not a regular file).
	ErrKeyUnavailable = fmt.Errorf("%w: the secret key file is missing or cannot be used", ErrLocked)
	// ErrCorrupt: a stored value does not open (altered, or moved under
	// another name) although the key matches.
	ErrCorrupt = errors.New("secrets: stored value is altered or not stored under this name")
	// ErrInvalidName: names match ^[a-z0-9][a-z0-9._-]{0,63}$.
	ErrInvalidName = errors.New("secrets: invalid name")
	// ErrReservedName: names starting with "_" belong to the store.
	ErrReservedName = errors.New("secrets: reserved name")
)

// LockReason says why the store is locked; "" when it is not.
type LockReason string

// The reasons a store is locked.
const (
	ReasonKeyMissing    LockReason = "missing"     // no key file, secrets stored
	ReasonKeyUnreadable LockReason = "unreadable"  // permission or I/O error
	ReasonKeyInvalid    LockReason = "invalid"     // not 32 bytes in base64
	ReasonKeyNotRegular LockReason = "not_regular" // link, directory, pipe...
	ReasonWrongKey      LockReason = "wrong_key"   // opens no stored secret
)

const (
	// formatV1 is the first byte of every sealed value.
	formatV1 = 1
	// adPrefix starts the associated data, followed by the format version
	// byte, ":" and the name.
	adPrefix = "orrby-secret:"
	// checkName holds the key check value.
	checkName = "_key_check"
	// checkPlain is what the check value seals.
	checkPlain = "orrby-key-check"
)

// Docker commands the lock messages give, for the volume of
// deploy/docker-compose.yml.
const (
	dockerChown = "docker run --rm -v orrby_data:/data alpine:3.24 chown 1000:1000 /data/secret.key"
	dockerMove  = "docker run --rm -v orrby_data:/data alpine:3.24 mv /data/secret.key /data/secret.key.bad"
)

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Entry describes a stored secret, without its value.
type Entry struct {
	Name      string
	UpdatedAt time.Time
}

// keyState is the key in use, or why there is none.
type keyState struct {
	aead   cipher.AEAD // nil while locked
	key    []byte      // the raw key, for DeriveKey; nil while locked
	err    error       // ErrWrongKey or ErrKeyUnavailable while locked
	reason LockReason
}

// Store reads and writes the secrets. It is safe for concurrent use.
type Store struct {
	q       *store.Queries
	db      *sql.DB
	logger  *slog.Logger
	keyPath string
	resetMu sync.Mutex
	state   atomic.Pointer[keyState]
}

// Open loads the key at keyPath and checks it against the migrated database.
// A key that is missing (while secrets are stored), unusable or does not
// match locks the store and is logged, but is not an error: the rest of
// Orrby keeps working. Only a database or random source failure is an error.
// logger may be nil.
func Open(ctx context.Context, db *sql.DB, logger *slog.Logger, keyPath string) (*Store, error) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	s := &Store{q: store.New(db), db: db, logger: logger, keyPath: keyPath}
	removeStaleTemps(keyPath, logger)

	n, err := s.q.CountSecrets(ctx)
	if err != nil {
		return nil, fmt.Errorf("secrets: count: %w", err)
	}

	key, err := readKey(keyPath, logger)
	var kerr *keyFileError
	switch {
	case err == nil:
	case errors.Is(err, os.ErrNotExist) && n == 0:
		// Nothing to lose: create the key (or take the one a concurrent
		// start just created).
		var created bool
		key, created, err = loadOrCreateKey(keyPath, logger)
		if errors.As(err, &kerr) {
			s.lock(kerr.reason, ErrKeyUnavailable, n, kerr.detail)
			return s, nil
		}
		if err != nil {
			return nil, fmt.Errorf("secrets: %w", err)
		}
		if created {
			logger.Info("created the secret key: back it up with orrby.db, or every secret will have to be entered again",
				"path", keyPath)
		}
	case errors.Is(err, os.ErrNotExist):
		s.lock(ReasonKeyMissing, ErrKeyUnavailable, n, "")
		return s, nil
	case errors.As(err, &kerr):
		s.lock(kerr.reason, ErrKeyUnavailable, n, kerr.detail)
		return s, nil
	default:
		return nil, fmt.Errorf("secrets: %w", err)
	}

	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	s.state.Store(&keyState{aead: aead, key: key})
	if err := s.checkKey(ctx, aead, n); err != nil {
		return nil, err
	}
	return s, nil
}

// checkKey compares the key with the stored secrets, through the check
// value, and records the key when nothing was stored with another one.
func (s *Store) checkKey(ctx context.Context, aead cipher.AEAD, n int64) error {
	sealed, err := s.q.GetSecret(ctx, checkName)
	hasCheck := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("secrets: read the key check: %w", err)
	}
	if hasCheck {
		if plain, err := openSealed(aead, checkName, sealed); err == nil && subtle.ConstantTimeCompare(plain, []byte(checkPlain)) == 1 {
			if n > 0 {
				s.logger.Info(fmt.Sprintf("secret key matches %d stored %s", n, plural(n)), "path", s.keyPath)
			}
			return nil
		}
	}

	switch {
	case n == 0 && !hasCheck:
		// A new store: nothing to say.
	case n == 0:
		s.logger.Info("the key check was made with another secret.key, but no secret was stored: recorded the current key",
			"path", s.keyPath)
	default:
		opens, err := s.opensAnySecret(ctx, aead)
		if err != nil {
			return err
		}
		if !opens {
			s.lock(ReasonWrongKey, ErrWrongKey, n, "")
			return nil
		}
		s.logger.Warn("the key check was missing or damaged, but the stored secrets open with secret.key: rewrote the check",
			"path", s.keyPath, "stored_secrets", n)
	}
	return s.put(ctx, s.q, aead, checkName, checkPlain)
}

// opensAnySecret reports whether aead opens at least one stored secret.
func (s *Store) opensAnySecret(ctx context.Context, aead cipher.AEAD) (bool, error) {
	rows, err := s.q.ListSealedSecrets(ctx)
	if err != nil {
		return false, fmt.Errorf("secrets: read the stored secrets: %w", err)
	}
	for _, r := range rows {
		if _, err := openSealed(aead, r.Name, r.Value); err == nil {
			return true, nil
		}
	}
	return false, nil
}

// lock locks the store and logs what to do about it.
func (s *Store) lock(reason LockReason, lockErr error, n int64, detail string) {
	s.state.Store(&keyState{err: lockErr, reason: reason})
	attrs := []any{"path", s.keyPath, "reason", string(reason), "stored_secrets", n}
	if detail != "" {
		attrs = append(attrs, "detail", detail)
	}
	msg := lockMessage(reason, n, detail)
	if reason == ReasonKeyMissing || reason == ReasonWrongKey {
		if old := latestSetAside(s.keyPath); old != "" {
			msg += ". A previous key was set aside as " + old +
				": if it is the right one, put it back as secret.key, then restart Orrby"
			attrs = append(attrs, "set_aside", old)
		}
	}
	s.logger.Error(msg, attrs...)
}

// lockMessage tells the administrator how to unlock the store, with only
// actions that exist.
func lockMessage(reason LockReason, n int64, detail string) string {
	held := fmt.Sprintf("orrby.db holds %d %s", n, plural(n))
	switch reason {
	case ReasonKeyMissing:
		return fmt.Sprintf("secret.key is missing but %s: restore it from your backup, then restart Orrby", held)
	case ReasonWrongKey:
		return fmt.Sprintf("secret.key does not match the stored secrets (%s): they cannot be read or changed. "+
			"Restore secret.key from the backup made with orrby.db, then restart Orrby", held)
	case ReasonKeyUnreadable:
		return fmt.Sprintf("secret.key cannot be read by Orrby (user id %d) and %s: the secrets are locked. "+
			"Give the file to Orrby's user, then restart Orrby. With Docker: %s", os.Getuid(), held, dockerChown)
	}
	what := "secret.key is not valid (" + detail + ")"
	if reason == ReasonKeyNotRegular {
		what = "secret.key is not a regular file (" + detail + ")"
	}
	if n == 0 {
		return what + ", and no secret is stored yet: set it aside, then restart Orrby, which creates a new key. " +
			"With Docker: " + dockerMove
	}
	return fmt.Sprintf("%s and %s: the secrets are locked. Set it aside, restore secret.key from your backup, "+
		"then restart Orrby. With Docker, to set it aside: %s", what, held, dockerMove)
}

func plural(n int64) string {
	if n == 1 {
		return "secret"
	}
	return "secrets"
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secrets: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secrets: %w", err)
	}
	return aead, nil
}

// Locked reports whether the secrets cannot be read or written.
func (s *Store) Locked() bool { return s.state.Load().err != nil }

// LockReason says why the store is locked, or "" if it is not.
func (s *Store) LockReason() LockReason { return s.state.Load().reason }

// unlocked returns the key in use, or the lock error.
func (s *Store) unlocked() (cipher.AEAD, error) {
	st := s.state.Load()
	if st.err != nil {
		return nil, st.err
	}
	return st.aead, nil
}

// DeriveKey returns n bytes (16 to 64) derived from the secret key for one
// purpose (HKDF-SHA256, the purpose as the info): a key of its own for a
// feature that must survive a restart, such as the version ids of the
// history, without ever exposing the secret key. The same purpose gives the
// same bytes for as long as the key file stays. ErrWrongKey or
// ErrKeyUnavailable while the store is locked.
func (s *Store) DeriveKey(purpose string, n int) ([]byte, error) {
	if purpose == "" || n < 16 || n > 64 {
		return nil, fmt.Errorf("secrets: derive key: bad purpose or length %d", n)
	}
	st := s.state.Load()
	if st.err != nil {
		return nil, st.err
	}
	out, err := hkdf.Key(sha256.New, st.key, nil, "orrby "+purpose, n)
	if err != nil {
		return nil, fmt.Errorf("secrets: derive key: %w", err)
	}
	return out, nil
}

// Put stores value under name, replacing any previous value.
func (s *Store) Put(ctx context.Context, name string, value Value) error {
	return s.putName(ctx, s.q, name, value)
}

// PutTx is Put inside the caller's transaction, so that settings and their
// secrets are saved together.
func (s *Store) PutTx(ctx context.Context, tx *sql.Tx, name string, value Value) error {
	return s.putName(ctx, s.q.WithTx(tx), name, value)
}

func (s *Store) putName(ctx context.Context, q *store.Queries, name string, value Value) error {
	if err := validateName(name); err != nil {
		return err
	}
	aead, err := s.unlocked()
	if err != nil {
		return err
	}
	return s.put(ctx, q, aead, name, value.Reveal())
}

// Get returns the secret stored under name.
func (s *Store) Get(ctx context.Context, name string) (Value, error) {
	if err := validateName(name); err != nil {
		return Value{}, err
	}
	aead, err := s.unlocked()
	if err != nil {
		return Value{}, err
	}
	sealed, err := s.q.GetSecret(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return Value{}, ErrNotFound
	}
	if err != nil {
		return Value{}, fmt.Errorf("secrets: read %q: %w", name, err)
	}
	plain, err := openSealed(aead, name, sealed)
	if err != nil {
		return Value{}, fmt.Errorf("%w: %q", ErrCorrupt, name)
	}
	return NewValue(string(plain)), nil
}

// List returns the secrets whose name starts with prefix ("" for all), by
// name, without their values. It works on a locked store too: names are not
// secret.
func (s *Store) List(ctx context.Context, prefix string) ([]Entry, error) {
	if prefix != "" {
		if err := validateName(prefix); err != nil {
			return nil, err
		}
	}
	rows, err := s.q.ListSecrets(ctx, prefix)
	if err != nil {
		return nil, fmt.Errorf("secrets: list %q: %w", prefix, err)
	}
	out := make([]Entry, 0, len(rows))
	for _, r := range rows {
		out = append(out, Entry{Name: r.Name, UpdatedAt: time.Unix(r.UpdatedAt, 0).UTC()})
	}
	return out, nil
}

// Delete removes the secret stored under name (ErrNotFound if there is
// none). It works on a locked store too.
func (s *Store) Delete(ctx context.Context, name string) error {
	if err := validateName(name); err != nil {
		return err
	}
	n, err := s.q.DeleteSecret(ctx, name)
	if err != nil {
		return fmt.Errorf("secrets: delete %q: %w", name, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeletePrefix removes every secret whose name starts with prefix, which
// must end with "." ("addon.oidc."), and returns how many went. It works on
// a locked store too.
func (s *Store) DeletePrefix(ctx context.Context, prefix string) (int64, error) {
	return s.deletePrefix(ctx, s.q, prefix)
}

// DeletePrefixTx is DeletePrefix inside the caller's transaction.
func (s *Store) DeletePrefixTx(ctx context.Context, tx *sql.Tx, prefix string) (int64, error) {
	return s.deletePrefix(ctx, s.q.WithTx(tx), prefix)
}

func (s *Store) deletePrefix(ctx context.Context, q *store.Queries, prefix string) (int64, error) {
	if err := validateName(prefix); err != nil {
		return 0, err
	}
	if !strings.HasSuffix(prefix, ".") {
		return 0, fmt.Errorf("%w: prefix %q must end with '.'", ErrInvalidName, prefix)
	}
	n, err := q.DeleteSecretsByPrefix(ctx, prefix)
	if err != nil {
		return 0, fmt.Errorf("secrets: delete %q: %w", prefix, err)
	}
	return n, nil
}

// Reset erases every secret and leaves any locked state; the secrets then
// have to be entered again. On a locked store, a new key is created and an
// existing key file is renamed secret.key.old-<UTC time> (never deleted).
//
// The order keeps a failure safe. The new key is first written to a
// temporary file; then one transaction erases the secrets and records the
// new key. If the transaction fails, the temporary file is removed and
// nothing else changed: secret.key, the secrets and the lock are as before.
// Only after the commit is the old key set aside and the new one put in
// place. If that fails, the database holds no secret any more, only the key
// check: the next start then finds nothing to lose, so it creates a key (or
// keeps the old one still in place) and records it, and the store opens.
// Until then the store stays locked.
func (s *Store) Reset(ctx context.Context) error {
	return s.ResetKeeping(ctx, nil)
}

// ResetKeeping is Reset, but the secrets in keep are written again, under
// the new key when there is one, in the same transaction that erases the
// others: a failure keeps everything as before, and a success never leaves
// the store without them. Turning the files encryption key's recovery key
// back into the vault goes through here (the files stay readable after the
// reset). The names are checked before anything changes.
func (s *Store) ResetKeeping(ctx context.Context, keep map[string]Value) error {
	for name := range keep {
		if err := validateName(name); err != nil { // the key check included
			return err
		}
	}
	s.resetMu.Lock()
	defer s.resetMu.Unlock()

	st := s.state.Load()
	aead, raw := st.aead, st.key
	var tmp string
	var encoded []byte
	if st.err != nil {
		var key []byte
		var err error
		key, encoded, tmp, err = newKeyFile(s.keyPath)
		if err != nil {
			return fmt.Errorf("secrets: reset: %w", err)
		}
		defer func() { _ = os.Remove(tmp) }()
		if aead, err = newAEAD(key); err != nil {
			return err
		}
		raw = key
	}

	if err := s.eraseAll(ctx, aead, keep); err != nil {
		return err
	}
	if tmp != "" {
		if err := s.replaceKey(tmp, encoded); err != nil {
			s.logger.Error("the stored secrets were erased, but the new secret key could not be put in place: "+
				"restart Orrby, which creates a new key", "path", s.keyPath, "error", err.Error())
			return fmt.Errorf("secrets: reset: the secrets were erased; restart Orrby to create a new key: %w", err)
		}
		s.logger.Info("created the secret key: back it up with orrby.db, or every secret will have to be entered again",
			"path", s.keyPath)
	}
	s.state.Store(&keyState{aead: aead, key: raw})
	s.logger.Warn("the stored secrets were erased: they have to be entered again")
	return nil
}

// eraseAll erases every secret, records aead's key check and writes keep
// again under aead, in one transaction.
func (s *Store) eraseAll(ctx context.Context, aead cipher.AEAD, keep map[string]Value) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("secrets: reset: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// Asked under the write lock, as inflight.Gate.RunTx asks (#329): a
	// reset asked by a request that a change of its account ended (its
	// administrator demoted in flight) erases nothing, even on a context
	// detached from the request.
	if err := inflight.Cause(ctx); err != nil {
		return fmt.Errorf("secrets: reset: %w", err)
	}
	q := s.q.WithTx(tx)
	if err := q.DeleteAllSecrets(ctx); err != nil {
		return fmt.Errorf("secrets: reset: %w", err)
	}
	if err := s.put(ctx, q, aead, checkName, checkPlain); err != nil {
		return err
	}
	for name, value := range keep {
		if err := s.put(ctx, q, aead, name, value.Reveal()); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("secrets: reset: %w", err)
	}
	return nil
}

// replaceKey sets the current key file aside, if any, and puts the new key
// written in tmp in its place.
func (s *Store) replaceKey(tmp string, encoded []byte) error {
	if _, err := os.Lstat(s.keyPath); err == nil {
		old, err := setAside(s.keyPath, time.Now())
		if err != nil {
			return err
		}
		s.logger.Warn("set the old secret key aside", "path", old)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := installKey(tmp, s.keyPath, encoded); err != nil {
		return err
	}
	_ = os.Remove(tmp)
	syncDir(filepath.Dir(s.keyPath))
	return nil
}

func (s *Store) put(ctx context.Context, q *store.Queries, aead cipher.AEAD, name, plain string) error {
	sealed, err := sealAs(aead, formatV1, name, []byte(plain))
	if err != nil {
		return err
	}
	if err := q.PutSecret(ctx, store.PutSecretParams{Name: name, Value: sealed}); err != nil {
		return fmt.Errorf("secrets: write %q: %w", name, err)
	}
	return nil
}

// sealAs returns version | nonce | AES-GCM(plain), bound to the version and
// name. Tests use it to forge another version.
func sealAs(aead cipher.AEAD, version byte, name string, plain []byte) ([]byte, error) {
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("secrets: nonce: %w", err)
	}
	out := make([]byte, 0, 1+len(nonce)+len(plain)+aead.Overhead())
	out = append(append(out, version), nonce...)
	return aead.Seal(out, nonce, plain, associatedData(version, name)), nil
}

// openSealed reverses sealAs for formatV1. Its error says nothing about the
// content.
func openSealed(aead cipher.AEAD, name string, sealed []byte) ([]byte, error) {
	ns := aead.NonceSize()
	if len(sealed) < 1+ns+aead.Overhead() || sealed[0] != formatV1 {
		return nil, ErrCorrupt
	}
	plain, err := aead.Open(nil, sealed[1:1+ns], sealed[1+ns:], associatedData(sealed[0], name))
	if err != nil {
		return nil, ErrCorrupt
	}
	return plain, nil
}

// associatedData binds a sealed value to its format version and name: a value
// moved under another name, or relabelled with another version, does not open.
func associatedData(version byte, name string) []byte {
	ad := make([]byte, 0, len(adPrefix)+2+len(name))
	ad = append(append(ad, adPrefix...), version, ':')
	return append(ad, name...)
}

// validateName validates a caller's name or prefix.
func validateName(name string) error {
	if strings.HasPrefix(name, "_") {
		return fmt.Errorf("%w: %q", ErrReservedName, name)
	}
	if !validName.MatchString(name) {
		return fmt.Errorf("%w: %q (lowercase letters, digits, '.', '_' and '-', at most 64)", ErrInvalidName, name)
	}
	return nil
}
