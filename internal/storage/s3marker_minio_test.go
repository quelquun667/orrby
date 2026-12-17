package storage

import (
	"io"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// TestS3MinioSweepMarkerPlain (MinIO, M1 of the 1.12.0 review): in every
// state, SweepMarkerKey is written plain by Put and PutChecked, and read
// as stored by Open, Stat and List, while any other key follows the state.
func TestS3MinioSweepMarkerPlain(t *testing.T) {
	cfg := minioConfig(t)
	c := testCrypt(t, filecrypt.StateOff)
	s, err := NewFactory(c).S3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := NewS3(cfg)
	ctx := t.Context()
	read := func(st Storage) string {
		t.Helper()
		o, err := st.Open(ctx, SweepMarkerKey)
		if err != nil {
			t.Fatalf("%s: Open = %v", c.State(), err)
		}
		defer func() { _ = o.Close() }()
		b, err := io.ReadAll(o)
		if err != nil {
			t.Fatalf("%s: read = %v", c.State(), err)
		}
		return string(b)
	}
	states := []filecrypt.State{filecrypt.StateOff, filecrypt.StateEncrypting, filecrypt.StateOn, filecrypt.StateDecrypting}
	for i, st := range states {
		c.SetState(st)
		tok := "token-" + string(st)
		if i%2 == 0 {
			_, err = s.Put(ctx, SweepMarkerKey, strings.NewReader(tok))
		} else {
			_, err = s.PutChecked(ctx, SweepMarkerKey, strings.NewReader(tok), int64(len(tok)))
		}
		if err != nil {
			t.Fatalf("%s: write = %v", st, err)
		}
		if raw := read(plain); raw != tok {
			t.Fatalf("%s: stored as %q, want plain %q", st, raw, tok)
		}
		for _, next := range states {
			c.SetState(next)
			if got := read(s); got != tok {
				t.Fatalf("written in %s, read in %s: %q", st, next, got)
			}
			if info, err := s.Stat(ctx, SweepMarkerKey); err != nil || info.Size != int64(len(tok)) {
				t.Fatalf("written in %s, Stat in %s = %+v, %v", st, next, info, err)
			}
			var size int64 = -2
			_ = s.List(ctx, func(l Listed) error {
				if l.Key == SweepMarkerKey {
					size = l.Info.Size
				}
				return nil
			})
			if size != int64(len(tok)) {
				t.Fatalf("written in %s, List in %s gives size %d", st, next, size)
			}
		}
	}
	// Any other key is still sealed in state on: the exception is the
	// marker's alone.
	c.SetState(filecrypt.StateOn)
	other := "11111111-1111-4111-8111-111111111111"
	if _, err := s.Put(ctx, other, strings.NewReader("content")); err != nil {
		t.Fatal(err)
	}
	o, err := plain.Open(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(o)
	_ = o.Close()
	if !strings.HasPrefix(string(b), "age-encryption.org/v1") {
		t.Fatalf("another key in state on stored as %q", b)
	}
}
