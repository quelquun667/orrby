package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addons/webdav"
)

// #329: the drive's GET and HEAD gave a stored x.html or x.js back with the
// type of its extension and the core's CSP (script-src 'self'), so the page
// ran its script on Orrby's origin. They now carry the three headers of the
// core's content route.
func TestDAVReaderServesFilesAsDownloads329(t *testing.T) {
	d := newDAVEnv(t)
	rw := davAuth("alex", d.rw)
	sp := "/" + d.space
	files := map[string]string{
		"x.html":      `<script src="x.js"></script>`,
		"x.js":        `alert(document.domain)`,
		"é \"q\".svg": `<svg onload="alert(1)"/>`,
	}
	for name, body := range files {
		wantStatus(t, d.dav(http.MethodPut, sp+"/"+strings.ReplaceAll(strings.ReplaceAll(name, " ", "%20"), `"`, "%22"), body, rw), http.StatusCreated)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, name := range []string{"x.html", "x.js"} {
			w := d.dav(method, sp+"/"+name, "", rw)
			wantStatus(t, w, http.StatusOK)
			h := w.Header()
			if got := h.Get("Content-Security-Policy"); got != "sandbox" {
				t.Errorf("%s %s: CSP = %q, want sandbox", method, name, got)
			}
			if got := h.Get("Content-Disposition"); !strings.HasPrefix(got, "attachment; filename=") || !strings.Contains(got, name) {
				t.Errorf("%s %s: Content-Disposition = %q", method, name, got)
			}
			if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("%s %s: X-Content-Type-Options = %q", method, name, got)
			}
		}
	}
	// The name is encoded as in the core: RFC 5987, with an ASCII fallback.
	w := d.dav(http.MethodGet, sp+"/%C3%A9%20%22q%22.svg", "", rw)
	wantStatus(t, w, http.StatusOK)
	if got := w.Header().Get("Content-Disposition"); got != `attachment; filename="_ _q_.svg"; filename*=UTF-8''%C3%A9%20%22q%22.svg` {
		t.Errorf("encoded name: Content-Disposition = %q", got)
	}
}

// #329: whatever an addon answers carries a sandbox with nothing allowed,
// unless the addon sets its own CSP (devices does, on the files it serves).
func TestAddonResponsesAreSandboxedByDefault329(t *testing.T) {
	page := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<script>alert(1)</script>")
	})
	own := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", "sandbox")
		w.WriteHeader(http.StatusOK)
	})
	silent := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	reg := fakeAddons{
		states:   map[string]AddonState{"page": AddonRunning, "own": AddonRunning, "silent": AddonRunning},
		handlers: map[string]http.Handler{"page": page, "own": own, "silent": silent},
	}
	e := newEnv(t, func(o *Options) { o.Addons = reg })
	admin := e.setupAdmin()
	for id, want := range map[string]string{
		"page":   "sandbox; default-src 'none'",
		"own":    "sandbox",
		"silent": "sandbox; default-src 'none'",
	} {
		w := e.do(http.MethodGet, "/api/v1/addons/"+id+"/x", nil, withCookie(admin))
		if got := w.Header().Get("Content-Security-Policy"); got != want {
			t.Errorf("addon %s: CSP = %q, want %q", id, got, want)
		}
	}
}

// trickle is a request body that gives one byte every step, for at most
// total, then ends.
type trickle struct {
	step, total time.Duration
	started     time.Time
}

func (t *trickle) Read(p []byte) (int, error) {
	if t.started.IsZero() {
		t.started = time.Now()
	}
	if time.Since(t.started) > t.total {
		return 0, io.EOF
	}
	time.Sleep(t.step)
	p[0] = 'x'
	return 1, nil
}

// #329: a PUT that sends one byte every so often (never idle for readIdle)
// kept its place for ever, and eight accounts could take the 32 places of
// the drive. A body below the minimum rate is cut and frees its place.
func TestDAVDripPutIsCutAndFreesItsPlace329(t *testing.T) {
	dav := webdav.New()
	dav.PutWindow = time.Second
	d := newDAVEnvFor(t, dav)
	e := d.testEnv
	rw := davAuth("alex", d.rw)

	// Four drip PUTs fill alex's places; the test's own guard (25 s) is
	// shorter than readIdle (60 s), the delay the drip would otherwise
	// ride on, and longer than the window.
	var wg sync.WaitGroup
	codes := make([]int, 4)
	var mu sync.Mutex
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPut, fmt.Sprintf("%s/%s/drip%d.bin", davAddonPath, d.space, i),
				&trickle{step: 200 * time.Millisecond, total: 9 * time.Second})
			r.Header.Set("Origin", testOrigin)
			rw(r)
			w := httptest.NewRecorder()
			e.h.ServeHTTP(w, r)
			mu.Lock()
			codes[i] = w.Code
			mu.Unlock()
		}()
	}
	began := time.Now()
	// While the drips run, the person's places are taken: a fifth PUT is
	// refused. Only logged: under -race the drips sometimes start after the
	// probe, and what the test proves is the cut and the freed place below.
	if full := d.dav(http.MethodPut, "/"+d.space+"/probe.txt", "x", rw); full.Code != http.StatusServiceUnavailable {
		t.Logf("the places were not all taken yet (%d)", full.Code)
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(25 * time.Second):
		t.Fatal("the drip PUTs were not cut")
	}
	// Cut by the window (1 s), not by the end of the body (9 s).
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("the drip PUTs ended after %v, not cut by the pace", took)
	}
	t.Logf("codes %v", codes)
	for i, c := range codes {
		if c == http.StatusCreated || c == http.StatusNoContent {
			t.Errorf("drip PUT %d saved its file (%d)", i, c)
		}
	}
	wantStatus(t, d.dav(http.MethodPut, "/"+d.space+"/other.txt", "x", rw), http.StatusCreated)
	wantStatus(t, d.dav(http.MethodGet, "/"+d.space+"/drip0.bin", "", rw), http.StatusNotFound)
}
