package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"

	"github.com/quelquun667/orrby/internal/secrets"
)

// Where the storage choice is kept. The kind and the S3 settings are rows of
// the settings table, written by the setup wizard (POST /setup) in the same
// transaction as the S3 keys; the keys are in the secrets store. There is no
// environment variable for S3 (owner's decision, 15/11/2026): one path only.
//
//	settings  storage_backend      "local" (also when missing) or "s3"
//	settings  storage.s3.endpoint  S3Config.Endpoint
//	settings  storage.s3.region    S3Config.Region ("" for us-east-1)
//	settings  storage.s3.bucket    S3Config.Bucket
//	settings  storage.s3.prefix    S3Config.Prefix, normalized ("" or "a/b/")
//	settings  storage.s3.path_style "true" or "false"
//	secrets   s3.default.access_key
//	secrets   s3.default.secret_key
//
// storage_backend keeps the name setup has written since phase 1 (the API
// field is storage.backend); "default" is the space name of the secrets
// (s3.<space>.<field>): one S3 storage per instance. Since 1.10.0 the
// storage can be moved after setup (internal/storagemove): the files are
// copied, then the switch rewrites storage_backend, storage.s3.* and
// s3.default.* in one transaction, and the Holder is Set to what Select
// builds from them. Until that commit, Select reads the source.
const (
	SettingKind        = "storage_backend"
	SettingS3Endpoint  = "storage.s3.endpoint"
	SettingS3Region    = "storage.s3.region"
	SettingS3Bucket    = "storage.s3.bucket"
	SettingS3Prefix    = "storage.s3.prefix"
	SettingS3PathStyle = "storage.s3.path_style"

	SecretS3AccessKey = "s3.default.access_key" //nolint:gosec // a secret's name, not a secret
	SecretS3SecretKey = "s3.default.secret_key" //nolint:gosec // same

	KindLocal = "local"
	KindS3    = "s3"
)

// The old storage a move keeps after its switch, until it is erased or
// forgotten (1.10.0): its kind and, for S3, where it is, as settings; its
// keys in the secrets store. The target's keys wait in the store as
// s3.target.* from the start of a move to its switch.
const (
	SettingOldKind        = "storage.old.kind" // KindLocal or KindS3
	SettingOldS3Endpoint  = "storage.old.s3.endpoint"
	SettingOldS3Region    = "storage.old.s3.region"
	SettingOldS3Bucket    = "storage.old.s3.bucket"
	SettingOldS3Prefix    = "storage.old.s3.prefix"
	SettingOldS3PathStyle = "storage.old.s3.path_style"

	SecretS3TargetAccessKey = "s3.target.access_key" //nolint:gosec // a secret's name, not a secret
	SecretS3TargetSecretKey = "s3.target.secret_key" //nolint:gosec // same
	SecretS3OldAccessKey    = "s3.old.access_key"    //nolint:gosec // same
	SecretS3OldSecretKey    = "s3.old.secret_key"    //nolint:gosec // same
)

// ErrUnavailable is wrapped by the errors of a storage that cannot serve now:
// S3 down or unreachable, or keys that cannot be read. The API answers 503
// storage_unavailable to it.
var ErrUnavailable = errors.New("storage: unavailable")

// State says whether the chosen storage can serve.
type State string

// The states of the chosen storage.
const (
	StateReady State = "ready" // built; S3 may still be down (see the checkup)
	// StateVaultLocked: S3 is chosen but the secrets store is locked, so its
	// keys cannot be read. Way out: Administration > Storage resets the store,
	// then the keys are entered again.
	StateVaultLocked State = "vault_locked"
	// StateKeysMissing: S3 is chosen but its keys are not in the store (it was
	// reset). Way out: enter the keys again in Administration > Storage.
	StateKeysMissing State = "keys_missing"
	// StateMisconfigured: the S3 settings are missing or invalid (should not
	// happen: setup validates them).
	StateMisconfigured State = "misconfigured"
)

// Status is the chosen storage and whether it serves.
type Status struct {
	Kind  string // KindLocal or KindS3
	State State
}

// Unavailable is the storage in place while the chosen one cannot be built:
// every call fails with an error wrapping ErrUnavailable. Orrby still starts,
// so that an admin can log in and repair it (Administration > Storage).
type Unavailable struct {
	State State
}

var _ Storage = Unavailable{}

func (u Unavailable) err() error { return fmt.Errorf("%w: %s", ErrUnavailable, u.State) }

// Put fails.
func (u Unavailable) Put(context.Context, string, io.Reader) (int64, error) { return 0, u.err() }

// Open fails.
func (u Unavailable) Open(context.Context, string) (Object, error) { return nil, u.err() }

// Stat fails.
func (u Unavailable) Stat(context.Context, string) (Info, error) { return Info{}, u.err() }

// Delete fails.
func (u Unavailable) Delete(context.Context, string) error { return u.err() }

// Holder is the storage the API uses: it hands every call to the current
// storage, which Set replaces without a restart (S3 keys entered again in
// Administration > Storage, S3 chosen by setup, the switch of a move). Its
// writes (Put, Adopt, Delete, Copy) pass its gate (gate.go) for the length
// of the call, so that a move's freeze holds them; its reads (Open, Stat,
// Current) never wait.
type Holder struct {
	mu     sync.RWMutex
	cur    Storage
	status Status
	gate   gate
}

var (
	_ Storage = (*Holder)(nil)
	_ Adopter = (*Holder)(nil)
)

// NewHolder returns a holder serving s.
func NewHolder(s Storage, st Status) *Holder { return &Holder{cur: s, status: st} }

// Set replaces the current storage. Calls already running finish on the old one.
func (h *Holder) Set(s Storage, st Status) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cur, h.status = s, st
}

// Current returns the current storage and its status.
func (h *Holder) Current() (Storage, Status) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.cur, h.status
}

func (h *Holder) get() Storage { s, _ := h.Current(); return s }

// Put hands the call to the current storage, through the gate.
func (h *Holder) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	st, release, err := h.BeginWrite(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	return st.Put(ctx, key, r)
}

// Open hands the call to the current storage.
func (h *Holder) Open(ctx context.Context, key string) (Object, error) {
	return h.get().Open(ctx, key)
}

// Stat hands the call to the current storage.
func (h *Holder) Stat(ctx context.Context, key string) (Info, error) {
	return h.get().Stat(ctx, key)
}

// Delete hands the call to the current storage, through the gate.
func (h *Holder) Delete(ctx context.Context, key string) error {
	st, release, err := h.BeginWrite(ctx)
	if err != nil {
		return err
	}
	defer release()
	return st.Delete(ctx, key)
}

// Adopt lets the current storage adopt the file when it can (local), and
// otherwise copies it with Put (S3; the file stays where it is); through
// the gate.
func (h *Holder) Adopt(ctx context.Context, key, path string) (int64, error) {
	s, release, err := h.BeginWrite(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	if a, ok := s.(Adopter); ok {
		return a.Adopt(ctx, key, path)
	}
	f, err := os.Open(path) //nolint:gosec // path is a finished upload, chosen by the server
	if err != nil {
		return 0, err
	}
	defer f.Close() //nolint:errcheck // read only
	return s.Put(ctx, key, f)
}

// SettingsReader reads one setting; sql.ErrNoRows when it is missing
// (store.Queries fits).
type SettingsReader interface {
	GetSetting(ctx context.Context, key string) (string, error)
}

// SecretsReader reads one secret (secrets.Store fits): an error matching
// secrets.ErrLocked when the store is locked, secrets.ErrNotFound when the
// secret is missing.
type SecretsReader interface {
	Get(ctx context.Context, name string) (secrets.Value, error)
}

// LoadS3Config reads the S3 settings and keys. The error wraps
// secrets.ErrLocked, secrets.ErrNotFound (keys missing) or sql.ErrNoRows (a
// setting missing).
func LoadS3Config(ctx context.Context, settings SettingsReader, vault SecretsReader) (S3Config, error) {
	var cfg S3Config
	var pathStyle string
	for key, dst := range map[string]*string{
		SettingS3Endpoint: &cfg.Endpoint, SettingS3Region: &cfg.Region, SettingS3Bucket: &cfg.Bucket,
		SettingS3Prefix: &cfg.Prefix, SettingS3PathStyle: &pathStyle,
	} {
		v, err := settings.GetSetting(ctx, key)
		if err != nil {
			return S3Config{}, fmt.Errorf("storage: read setting %s: %w", key, err)
		}
		*dst = v
	}
	ps, err := strconv.ParseBool(pathStyle)
	if err != nil {
		return S3Config{}, fmt.Errorf("storage: setting %s: %w", SettingS3PathStyle, err)
	}
	cfg.PathStyle = ps
	if cfg.AccessKey, err = vault.Get(ctx, SecretS3AccessKey); err != nil {
		return S3Config{}, fmt.Errorf("storage: read S3 access key: %w", err)
	}
	if cfg.SecretKey, err = vault.Get(ctx, SecretS3SecretKey); err != nil {
		return S3Config{}, fmt.Errorf("storage: read S3 secret key: %w", err)
	}
	return cfg, nil
}

// Select builds the storage chosen at setup, at start:
//   - storage_backend missing (setup not done, or done before phase 3) or
//     "local": Local in localRoot;
//   - "s3": S3 from LoadS3Config. When it cannot be built (store locked, keys
//     missing, settings invalid), Select returns Unavailable with that state
//     and no error: Orrby starts, logs in, serves the admin pages and the
//     checkup; file requests answer 503 storage_unavailable until an admin
//     repairs it in Administration > Storage. Select never contacts S3: a
//     service that is down shows in the checkup and in 503s, not here.
//
// The error is only for what stops Orrby: the database, an unknown
// storage_backend, or a local root that cannot be created.
func Select(ctx context.Context, settings SettingsReader, vault SecretsReader, localRoot string) (Storage, Status, error) {
	return selectWith(ctx, settings, vault, localRoot, NewLocal, NewS3)
}

// selectWith is Select building with newLocal and newS3 (Factory.Select
// passes its own).
func selectWith(ctx context.Context, settings SettingsReader, vault SecretsReader, localRoot string,
	newLocal func(string) (*Local, error), newS3 func(S3Config) (*S3, error)) (Storage, Status, error) {
	kind, err := settings.GetSetting(ctx, SettingKind)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		kind = KindLocal
	case err != nil:
		return nil, Status{}, fmt.Errorf("storage: read setting %s: %w", SettingKind, err)
	}
	switch kind {
	case KindLocal:
		l, err := newLocal(localRoot)
		if err != nil {
			return nil, Status{}, err
		}
		return l, Status{Kind: KindLocal, State: StateReady}, nil
	case KindS3:
		cfg, err := LoadS3Config(ctx, settings, vault)
		state, err := StateFor(err)
		if err != nil {
			return nil, Status{}, err
		}
		if state == StateReady {
			s, err := newS3(cfg)
			if err == nil {
				return s, Status{Kind: KindS3, State: StateReady}, nil
			}
			state = StateMisconfigured
		}
		return Unavailable{State: state}, Status{Kind: KindS3, State: state}, nil
	default:
		return nil, Status{}, fmt.Errorf("storage: setting %s is %q, expected %q or %q", SettingKind, kind, KindLocal, KindS3)
	}
}

// StateFor is the state of an S3 storage whose LoadS3Config returned err:
// ready when err is nil, vault_locked, keys_missing or misconfigured when it
// says why the keys or settings cannot be used. Another error (the database)
// is returned as is.
func StateFor(err error) (State, error) {
	switch {
	case err == nil:
		return StateReady, nil
	case errors.Is(err, secrets.ErrLocked):
		return StateVaultLocked, nil
	case errors.Is(err, secrets.ErrNotFound), errors.Is(err, secrets.ErrCorrupt):
		return StateKeysMissing, nil
	case errors.Is(err, sql.ErrNoRows), !isStoreError(err):
		return StateMisconfigured, nil
	}
	return "", err
}

// isStoreError reports whether err came from reading the database (not from
// a value that is missing or malformed), which must stop Orrby.
func isStoreError(err error) bool {
	var numErr *strconv.NumError
	return !errors.As(err, &numErr)
}
