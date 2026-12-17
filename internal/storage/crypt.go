package storage

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
)

// Crypt is the encryption of the managed S3 storage, shared by every S3
// the factory builds (a Holder.Set after new keys keeps it): the state of
// the files and the keyring, both read at each call.
type Crypt struct {
	state atomic.Pointer[filecrypt.State]
	ring  atomic.Pointer[filecrypt.Keyring]
}

// NewCrypt is off, with a locked ring.
func NewCrypt() *Crypt {
	c := &Crypt{}
	c.SetState(filecrypt.StateOff)
	return c
}

// State is the state of the files.
func (c *Crypt) State() filecrypt.State { return *c.state.Load() }

// SetState changes the state: only under Holder.Freeze (R3); Load is the
// one exception (at boot, before any write, and after a restore).
func (c *Crypt) SetState(s filecrypt.State) { c.state.Store(&s) }

// Ring is the keyring; nil when locked.
func (c *Crypt) Ring() *filecrypt.Keyring { return c.ring.Load() }

// SetRing replaces the keyring; nil locks it.
func (c *Crypt) SetRing(r *filecrypt.Keyring) { c.ring.Store(r) }

// filesKeySecret is the name of a files key in the secrets store.
func filesKeySecret(id string) string { return "files.key." + id }

// Load reads files_crypt and the key from the vault: at boot, after a
// restore, after a vault reset or new S3 keys. The state is always the
// database's once its row is read. The ring: open and empty when no key is
// made; the key of files_crypt.key_id; locked when the vault is locked or
// the key cannot be read (an encrypted object then answers ErrKeyLocked,
// never plain bytes). An error says what could not be loaded.
func (c *Crypt) Load(ctx context.Context, q *store.Queries, vault SecretsReader) error {
	row, err := q.GetFilesCrypt(ctx)
	if err != nil {
		return fmt.Errorf("storage: read files_crypt: %w", err)
	}
	st := filecrypt.State(row.State)
	switch st {
	case filecrypt.StateOff, filecrypt.StateEncrypting, filecrypt.StateOn, filecrypt.StateDecrypting:
	default:
		return fmt.Errorf("storage: files_crypt in an unknown state %q", row.State)
	}
	c.SetState(st)
	if row.KeyID == "" {
		ring, err := filecrypt.NewKeyring(nil)
		if err != nil {
			return err
		}
		c.SetRing(ring)
		return nil
	}
	ring, err := loadRing(ctx, vault, row.KeyID)
	if err != nil {
		c.SetRing(nil)
		if errors.Is(err, secrets.ErrLocked) {
			return nil // a locked vault is a state, not a failure: Ring() says it
		}
		return err
	}
	c.SetRing(ring)
	return nil
}

func loadRing(ctx context.Context, vault SecretsReader, id string) (*filecrypt.Keyring, error) {
	v, err := vault.Get(ctx, filesKeySecret(id))
	if err != nil {
		return nil, fmt.Errorf("storage: files key %s: %w", id, err)
	}
	key, err := base64.StdEncoding.DecodeString(v.Reveal())
	if err != nil {
		return nil, fmt.Errorf("storage: files key %s: not base64", id)
	}
	ring, err := filecrypt.NewKeyring(map[string][]byte{id: key})
	if err != nil {
		return nil, fmt.Errorf("storage: files key %s does not hold together", id)
	}
	return ring, nil
}

func (c *Crypt) describe() string {
	if c == nil {
		return "storage.Crypt(nil)"
	}
	ring := "locked"
	if r := c.Ring(); r != nil {
		ring = r.String()
	}
	return "storage.Crypt{state: " + string(c.State()) + ", ring: " + ring + "}"
}

// String, GoString, Format and LogValue never show a key (R2).
func (c *Crypt) String() string             { return c.describe() }
func (c *Crypt) GoString() string           { return c.describe() }
func (c *Crypt) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(c.describe())) }
func (c *Crypt) LogValue() slog.Value       { return slog.StringValue(c.describe()) }

// ErrObjectChanged: the object was replaced between two requests of one
// read (412 on its ETag). Not ErrUnavailable: S3 answers.
var ErrObjectChanged = errors.New("storage: the object was replaced during the read")

// RawObjects reads and writes an object's bytes as they are stored (the
// pass only). Not a Storage: nothing else may hold one.
type RawObjects interface {
	// GetRaw: the whole object, its ETag and VersionID.
	GetRaw(ctx context.Context, key string) (RawObject, error)
	// PutTemp writes under <prefix>.orrby-crypt-<key>.
	PutTemp(ctx context.Context, key string, r io.Reader, size int64) (versionID string, err error)
	OpenTemp(ctx context.Context, key string) (io.ReadCloser, int64, error)
	// PromoteTemp: server copy of the temporary onto key, the source
	// pinned by ifMatch (the temporary's ETag).
	PromoteTemp(ctx context.Context, key, ifMatch string) (size int64, err error)
	DeleteTemp(ctx context.Context, key, versionID string) error
	DeleteVersion(ctx context.Context, key, versionID string) error
	// ListTemps: every <prefix>.orrby-crypt-* object (B-B3).
	ListTemps(ctx context.Context) ([]TempObject, error)
	// AbortTemps: the unfinished multipart uploads under
	// <prefix>.orrby-crypt- (B-B3).
	AbortTemps(ctx context.Context) error
	// Probe: the bucket answers (BucketExists; B-B4).
	Probe(ctx context.Context) error
}

// RawObject is an object as stored.
type RawObject struct {
	Body            io.ReadCloser
	Size            int64
	ETag, VersionID string
}

// TempObject is a temporary of the pass; Key is the object key it is for.
type TempObject struct{ Key, VersionID string }

// RawProvider is implemented by *S3 only.
type RawProvider interface{ RawObjects() RawObjects }

// BucketGuards is what a bucket keeps of the objects it replaces (V1).
type BucketGuards = filecrypt.Guards

// Factory builds every storage of the server (R1: only the managed S3
// encrypts). Declared here so that the other parts compile; STOCKAGE gives
// S3 its Crypt and moves it to factory.go. Until then nothing encrypts.
type Factory struct{ crypt *Crypt }

// NewFactory builds with c.
func NewFactory(c *Crypt) *Factory { return &Factory{crypt: c} }

// Crypt is the encryption shared by the S3 storages the factory builds.
func (f *Factory) Crypt() *Crypt { return f.crypt }

// Local never encrypts (R1).
func (f *Factory) Local(root string) (*Local, error) { return NewLocal(root) }

// S3 is the managed storage's S3: it shares f.Crypt().
func (f *Factory) S3(cfg S3Config) (*S3, error) { return NewS3(cfg) }

// S3Plain never encrypts: the 1.11.1 behaviour, for the old storage of a
// move (A-M4).
func (f *Factory) S3Plain(cfg S3Config) (*S3, error) { return NewS3(cfg) }

// Select is storage.Select through f.Local and f.S3.
func (f *Factory) Select(ctx context.Context, settings SettingsReader, vault SecretsReader,
	localRoot string) (Storage, Status, error) {
	return Select(ctx, settings, vault, localRoot)
}
