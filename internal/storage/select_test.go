package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/secrets"
)

type fakeSettings map[string]string

func (f fakeSettings) GetSetting(_ context.Context, key string) (string, error) {
	v, ok := f[key]
	if !ok {
		return "", sql.ErrNoRows
	}
	return v, nil
}

type fakeVault struct {
	values map[string]string
	err    error
}

func (f fakeVault) Get(_ context.Context, name string) (secrets.Value, error) {
	if f.err != nil {
		return secrets.Value{}, f.err
	}
	v, ok := f.values[name]
	if !ok {
		return secrets.Value{}, secrets.ErrNotFound
	}
	return secrets.NewValue(v), nil
}

func s3Settings() fakeSettings {
	return fakeSettings{
		SettingKind: KindS3, SettingS3Endpoint: "http://minio:9000", SettingS3Region: "",
		SettingS3Bucket: "orrby", SettingS3Prefix: "", SettingS3PathStyle: "true",
	}
}

func TestSelect(t *testing.T) {
	keys := fakeVault{values: map[string]string{SecretS3AccessKey: "ak", SecretS3SecretKey: "sk"}}
	for _, tc := range []struct {
		name     string
		settings fakeSettings
		vault    fakeVault
		kind     string
		state    State
	}{
		{"nothing chosen yet is local", fakeSettings{}, fakeVault{}, KindLocal, StateReady},
		{"local", fakeSettings{SettingKind: KindLocal}, fakeVault{}, KindLocal, StateReady},
		{"S3 with a locked store", s3Settings(), fakeVault{err: secrets.ErrWrongKey}, KindS3, StateVaultLocked},
		{"S3 after a reset", s3Settings(), fakeVault{}, KindS3, StateKeysMissing},
		{"S3 with a bad path style", func() fakeSettings {
			s := s3Settings()
			s[SettingS3PathStyle] = "maybe"
			return s
		}(), keys, KindS3, StateMisconfigured},
		{"S3 with a setting missing", func() fakeSettings {
			s := s3Settings()
			delete(s, SettingS3Bucket)
			return s
		}(), keys, KindS3, StateMisconfigured},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, st, err := Select(context.Background(), tc.settings, tc.vault, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if st.Kind != tc.kind || st.State != tc.state {
				t.Errorf("status = %+v, want %s %s", st, tc.kind, tc.state)
			}
			if tc.state != StateReady {
				if _, err := s.Stat(context.Background(), "x"); !errors.Is(err, ErrUnavailable) {
					t.Errorf("Stat on an unavailable storage = %v, want ErrUnavailable", err)
				}
			}
		})
	}
}

func TestSelectRefusesUnknownKind(t *testing.T) {
	if _, _, err := Select(context.Background(), fakeSettings{SettingKind: "ftp"}, fakeVault{}, t.TempDir()); err == nil {
		t.Fatal("an unknown storage_backend must stop Orrby")
	}
}

func TestLoadS3Config(t *testing.T) {
	keys := fakeVault{values: map[string]string{SecretS3AccessKey: "ak", SecretS3SecretKey: "sk"}}
	cfg, err := LoadS3Config(context.Background(), s3Settings(), keys)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Endpoint != "http://minio:9000" || cfg.Bucket != "orrby" || !cfg.PathStyle ||
		cfg.AccessKey.Reveal() != "ak" || cfg.SecretKey.Reveal() != "sk" {
		t.Errorf("config = %+v", cfg)
	}
	if fields := cfg.Validate(); len(fields) != 0 {
		t.Errorf("a loaded config is refused: %v", fields)
	}
}

func TestS3ConfigValidate(t *testing.T) {
	ok := S3Config{Endpoint: "https://s3.example.com", Bucket: "my-bucket", Prefix: "orrby/",
		AccessKey: secrets.NewValue("a"), SecretKey: secrets.NewValue("s")}
	for _, tc := range []struct {
		name  string
		edit  func(*S3Config)
		field string
		code  string
	}{
		{"no endpoint", func(c *S3Config) { c.Endpoint = "" }, "endpoint", "required"},
		{"endpoint without scheme", func(c *S3Config) { c.Endpoint = "s3.example.com" }, "endpoint", "invalid"},
		{"endpoint with a path", func(c *S3Config) { c.Endpoint = "https://s3.example.com/bucket" }, "endpoint", "invalid"},
		{"endpoint with user info", func(c *S3Config) { c.Endpoint = "https://a:b@s3.example.com" }, "endpoint", "invalid"},
		{"no bucket", func(c *S3Config) { c.Bucket = "" }, "bucket", "required"},
		{"bucket in capitals", func(c *S3Config) { c.Bucket = "MyBucket" }, "bucket", "invalid"},
		{"prefix not normalized", func(c *S3Config) { c.Prefix = "/orrby" }, "prefix", "invalid"},
		{"prefix too long", func(c *S3Config) { c.Prefix = strings.Repeat("a", 300) + "/" }, "prefix", "too_long"},
		{"no access key", func(c *S3Config) { c.AccessKey = secrets.Value{} }, "accessKey", "required"},
		{"no secret key", func(c *S3Config) { c.SecretKey = secrets.NewValue("") }, "secretKey", "required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := ok
			tc.edit(&c)
			if got := c.Validate(); got[tc.field] != tc.code || len(got) != 1 {
				t.Errorf("Validate() = %v, want %s: %s", got, tc.field, tc.code)
			}
		})
	}
	if got := ok.Validate(); len(got) != 0 {
		t.Errorf("a good config is refused: %v", got)
	}
}

func TestNormalizePrefix(t *testing.T) {
	for in, want := range map[string]string{"": "", " / ": "", "orrby": "orrby/", " /a/b/ ": "a/b/"} {
		if got := NormalizePrefix(in); got != want {
			t.Errorf("NormalizePrefix(%q) = %q, want %q", in, got, want)
		}
	}
}

// putOnly is a storage that cannot adopt, like S3.
type putOnly struct{ Storage }

func TestHolderAdoptCopiesWhenTheStorageCannotAdopt(t *testing.T) {
	ctx := context.Background()
	local, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := NewHolder(putOnly{local}, Status{Kind: KindS3, State: StateReady})
	src := filepath.Join(t.TempDir(), "upload")
	if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	const key = "0123abcd-0000-4000-8000-000000000000"
	if n, err := h.Adopt(ctx, key, src); err != nil || n != 5 {
		t.Fatalf("Adopt = %d, %v", n, err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Errorf("the upload must stay in place: %v", err)
	}
	h.Set(Unavailable{State: StateKeysMissing}, Status{Kind: KindS3, State: StateKeysMissing})
	if _, err := h.Open(ctx, key); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Open after Set = %v, want ErrUnavailable", err)
	}
	if _, st := h.Current(); st.State != StateKeysMissing {
		t.Errorf("status = %+v", st)
	}
}
