package storage

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// TestS3MinioCryptMixedEmpty: TestS3CryptMixedEmpty on a real service,
// whose 416 for the first window of an empty object is checked (A-M1).
func TestS3MinioCryptMixedEmpty(t *testing.T) {
	cfg := minioConfig(t)
	c := testCrypt(t, filecrypt.StateEncrypting)
	s, err := NewFactory(c).S3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := NewS3(cfg)
	key := uuid.NewString()
	if _, err := plain.Put(t.Context(), key, bytes.NewReader(nil)); err != nil {
		t.Fatal(err)
	}
	opts := minio.GetObjectOptions{}
	_ = opts.SetRange(0, filecrypt.FirstWindow-1)
	_, _, _, err = minio.Core{Client: s.client}.GetObject(t.Context(), cfg.Bucket, cfg.Prefix+key, opts)
	if code := minio.ToErrorResponse(err).StatusCode; code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("first window of an empty object: %v (status %d), want 416", err, code)
	}
	for _, st := range []filecrypt.State{filecrypt.StateEncrypting, filecrypt.StateDecrypting} {
		c.SetState(st)
		obj, err := s.Open(t.Context(), key)
		if err != nil {
			t.Fatalf("%s: Open = %v", st, err)
		}
		b, err := io.ReadAll(obj)
		_ = obj.Close()
		if err != nil || len(b) != 0 || obj.Info().Size != 0 {
			t.Fatalf("%s: read %d bytes, %v", st, len(b), err)
		}
		if info, err := s.Stat(t.Context(), key); err != nil || info.Size != 0 {
			t.Fatalf("%s: Stat = %+v, %v", st, info, err)
		}
	}
	c.SetState(filecrypt.StateOn)
	if _, err := s.Open(t.Context(), key); !errors.Is(err, filecrypt.ErrNotOurs) {
		t.Fatalf("on: Open = %v, want ErrNotOurs", err)
	}
	data := []byte("sealed on a real service")
	sealedKey := uuid.NewString()
	if _, err := s.Put(t.Context(), sealedKey, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	obj, err := s.Open(t.Context(), sealedKey)
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close() //nolint:errcheck // test
	if b, err := io.ReadAll(obj); err != nil || !bytes.Equal(b, data) {
		t.Fatalf("sealed object read back: %q, %v", b, err)
	}
}
