package api

import (
	"encoding/hex"
	"net/http"
	"testing"
)

// TestLinkAddressesKept holds the promise on links (docs/compatibility.md,
// "Your links"): a share or drop link keeps its address /s/<token> from one
// 1.x version to the next. The token below has the form of a 1.0 token (22
// characters, 16 random bytes in base64url) and the key is what 1.0 stores
// for it (its SHA-256, the lookup key). Both are written here once and never
// recomputed: a change of the token's form or of the stored key, which would
// leave every link already sent dead, fails this test.
func TestLinkAddressesKept(t *testing.T) {
	t.Parallel()
	const (
		token = "T3JyYnktMS4wLWxpbmshIQ" //nolint:gosec // a made-up token
		key   = "2a09fe946beb2b587f44e5028a9a1ce903ac4c28b6704b5a75c361e25857ac94"
	)
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "notes.txt", "hello world")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1"})
	stored, err := hex.DecodeString(key)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE share_links SET token_hash = ? WHERE id = ?`, stored, l.Link.ID)

	// The visitor's API answers for the old token, and no longer for the
	// one the link was made with (the key was really replaced).
	wantStatus(t, f.pub(http.MethodGet, token, "", nil), http.StatusOK)
	wantError(t, f.pub(http.MethodGet, l.token, "", nil), http.StatusNotFound, "link_unavailable")
	// The page the address opens.
	rec := f.do(http.MethodGet, "/s/"+token, nil)
	wantStatus(t, rec, http.StatusOK)
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("/s/<token>: Referrer-Policy %q, want no-referrer", got)
	}
}
