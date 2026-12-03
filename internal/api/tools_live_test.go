package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/tools"
)

// onFirstWrite records a response and calls do once its first bytes are
// written: the job ends (revoke) or the token expires while the file is
// being sent.
type onFirstWrite struct {
	*httptest.ResponseRecorder
	do   func()
	done bool
}

func (w *onFirstWrite) Write(p []byte) (int, error) {
	if !w.done {
		w.done = true
		w.do()
	}
	return w.ResponseRecorder.Write(p)
}

// A request in progress stops sending once its token is revoked or expired:
// the end of the job is the end of what the token opens, not the end of the
// connection.
func TestToolsBlobStopsOnceTheTokenIsGone(t *testing.T) {
	te := newToolsEnv(t)
	const size = 512 << 10
	te.addFile("big", te.adminSpace, "", "big.mp4", strings.Repeat("v", size))
	g, err := te.srv.toolGrant(t.Context(), "big")
	if err != nil {
		t.Fatal(err)
	}
	send := func(during func(revoke func())) int {
		token, revoke, err := te.client.Tokens().Issue(g)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(revoke)
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, tools.BlobPath+token, http.NoBody)
		w := &onFirstWrite{ResponseRecorder: httptest.NewRecorder(), do: func() { during(revoke) }}
		te.srv.ToolsHandler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status %d", w.Code)
		}
		return w.Body.Len()
	}
	if n := send(func(func()) {}); n != size {
		t.Fatalf("a live token sent %d bytes of %d", n, size)
	}
	if n := send(func(revoke func()) { revoke() }); n >= size {
		t.Errorf("revoked during the request: %d bytes of %d sent", n, size)
	}
	if n := send(func(func()) { te.advance(tools.TokenTTL) }); n >= size {
		t.Errorf("expired during the request: %d bytes of %d sent", n, size)
	}
}
