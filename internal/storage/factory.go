package storage

import "context"

// Factory builds every storage of the server (R1: only the managed S3
// encrypts). No file outside this one and select.go calls NewLocal, NewS3
// or Select, but the thumbnails of the mounted spaces and the probe object
// (TestStorageBuiltByFactory). A nil Factory builds storages that never
// encrypt.
type Factory struct{ crypt *Crypt }

// NewFactory builds with c, shared by every S3 of the managed storage.
func NewFactory(c *Crypt) *Factory { return &Factory{crypt: c} }

// Crypt is the encryption shared by the S3 storages the factory builds.
func (f *Factory) Crypt() *Crypt {
	if f == nil {
		return nil
	}
	return f.crypt
}

// Local never encrypts (R1).
func (f *Factory) Local(root string) (*Local, error) { return NewLocal(root) }

// S3 is the managed storage's S3: it shares f.Crypt(), whose state and
// keyring it reads at each call.
func (f *Factory) S3(cfg S3Config) (*S3, error) {
	s, err := NewS3(cfg)
	if err != nil {
		return nil, err
	}
	s.crypt = f.Crypt()
	return s, nil
}

// S3Plain never encrypts: the 1.11.1 behaviour, for the old storage of a
// move (A-M4).
func (f *Factory) S3Plain(cfg S3Config) (*S3, error) { return NewS3(cfg) }

// Select is storage.Select through f.Local and f.S3.
func (f *Factory) Select(ctx context.Context, settings SettingsReader, vault SecretsReader,
	localRoot string) (Storage, Status, error) {
	return selectWith(ctx, settings, vault, localRoot, f.Local, f.S3)
}

// Encrypted reports whether s follows the encryption of the managed
// storage (built by Factory.S3), whatever its state: false for S3Plain and
// NewS3.
func (s *S3) Encrypted() bool { return s.crypt != nil }
