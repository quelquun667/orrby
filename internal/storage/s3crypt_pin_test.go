package storage

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// TestS3CryptReadPinnedAcrossRanges: an encrypted object read in two GETs
// (the first window at Open, the rest by a range GET once the read goes
// past it) and replaced between them, by the same bytes encrypted again,
// answers ErrObjectChanged: the range GET is pinned by the ETag of the
// first. Never a mix of the two objects, nor a damaged object, which the
// caller would take for a broken file rather than reopen it (a server
// backup reopens on ErrObjectChanged).
func TestS3CryptReadPinnedAcrossRanges(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	key := uuid.NewString()
	data := randomBytes(300_000)
	if _, err := e.s.Put(t.Context(), key, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	obj, err := e.s.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close()           //nolint:errcheck // test
	first := make([]byte, 1000) // inside the first window: no second GET yet
	if _, err := io.ReadFull(obj, first); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, data[:1000]) {
		t.Fatal("the first bytes differ from the object written")
	}
	if _, err := e.s.Put(t.Context(), key, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	rest, err := io.ReadAll(obj)
	if !errors.Is(err, ErrObjectChanged) {
		t.Fatalf("read past the first window of a replaced object = %v, want ErrObjectChanged", err)
	}
	if len(rest) > 0 && !bytes.Equal(rest, data[1000:1000+len(rest)]) {
		t.Fatalf("%d bytes served after the replacement differ from the object first opened", len(rest))
	}
	// Opened again, the object reads whole and right.
	if b, _ := readObject(t, e.s, key); !bytes.Equal(b, data) {
		t.Fatal("the object opened again differs from what was written")
	}
}
