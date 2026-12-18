package api

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// cryptRing puts a new random key in Crypt and returns the ring.
func cryptRing(t *testing.T, c *storage.Crypt) {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	ring, err := filecrypt.NewKeyring(map[string][]byte{filecrypt.KeyID(key): key})
	if err != nil {
		t.Fatal(err)
	}
	c.SetRing(ring)
}

// TestDownloadEncryptedRanges (MinIO): in state on a file is stored
// encrypted (the bucket never holds the content), and every Range around
// the 64 KiB chunks reads the right bytes; an object of 1.11.1 in the
// clear reads in a mixed state and is refused in state on; an object of
// another key is refused with its code.
func TestDownloadEncryptedRanges(t *testing.T) {
	e, admin := newCryptEnv(t, storage.KindS3, minioCryptBackend(t))
	c := withCookie(admin)
	crypt := e.srv.factory.Crypt()
	var spaceID int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT id FROM spaces ORDER BY id LIMIT 1`).Scan(&spaceID); err != nil {
		t.Fatal(err)
	}
	// Written by 1.11.1: in the clear, state off.
	old := []byte("written in the clear before the encryption")
	oldID := e.putFile(spaceID, "old.txt", old)
	cryptRing(t, crypt)
	crypt.SetState(filecrypt.StateOn)
	content := make([]byte, 3*65536+17)
	if _, err := rand.Read(content); err != nil {
		t.Fatal(err)
	}
	id := e.putFile(spaceID, "big.bin", content)
	cur, _ := e.srv.blobs.Current()
	raw, err := cur.(storage.RawProvider).RawObjects().GetRaw(t.Context(), keyOf("big.bin"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(raw.Body)
	_ = raw.Body.Close()
	if err != nil || !bytes.HasPrefix(b, []byte("age-encryption.org/v1\n")) || bytes.Contains(b, content[:64]) {
		t.Fatalf("the bucket holds %d bytes that are not ours (%v)", len(b), err)
	}
	size := len(content)
	for _, start := range []int{0, 65535, 65536, 65537, size - 1} {
		end := min(start+99, size-1)
		rec := e.do(http.MethodGet, "/api/v1/nodes/"+id+"/download", nil, c, func(r *http.Request) {
			r.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		})
		if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), content[start:end+1]) {
			t.Errorf("Range from %d: %d, %d bytes", start, rec.Code, rec.Body.Len())
		}
	}
	rec := e.do(http.MethodGet, "/api/v1/nodes/"+id+"/download", nil, c)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), content) {
		t.Errorf("whole download: %d, %d bytes", rec.Code, rec.Body.Len())
	}
	// The object of 1.11.1: refused in state on (R5), read in a pass.
	var logs bytes.Buffer
	e.srv.logger = slog.New(slog.NewTextHandler(&logs, nil))
	wantError(t, e.do(http.MethodGet, "/api/v1/nodes/"+oldID+"/download", nil, c), http.StatusInternalServerError, "file_damaged")
	// F2: the line names the object of the bucket (a UUID under the prefix),
	// not only the node.
	if got := logs.String(); !strings.Contains(got, "encrypted object refused") ||
		!regexp.MustCompile(`object=orrby/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`).MatchString(got) {
		t.Errorf("the line of the damaged object: %s", got)
	}
	crypt.SetState(filecrypt.StateEncrypting)
	if rec := e.do(http.MethodGet, "/api/v1/nodes/"+oldID+"/download", nil, c); rec.Code != http.StatusOK || rec.Body.String() != string(old) {
		t.Errorf("the old object in a pass: %d %q", rec.Code, rec.Body.String())
	}
	// Another key: refused, never served.
	cryptRing(t, crypt)
	wantError(t, e.do(http.MethodGet, "/api/v1/nodes/"+id+"/download", nil, c), http.StatusInternalServerError, "files_key_unknown")
}
