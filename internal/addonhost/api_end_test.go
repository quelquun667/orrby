package addonhost

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// An addon's handler never sees the session cookie, nor the Authorization
// header but on the drive's address (#292): the core checked them already.
func TestAddonSeesNoSecrets(t *testing.T) {
	dav := &loopSpy{fake: &fake{id: "webdav"}, caps: []string{addon.CapAPILoopback}}
	probe := &loopSpy{fake: &fake{id: "probe"}}
	e := loopEnv(t, []string{"webdav", "probe"}, dav, probe)
	rec := e.do(http.MethodPost, "/api/v1/account/tokens", `{"name":"sync","scope":"read_write"}`, e.admin)
	e.want(rec, http.StatusCreated)
	var created struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Secret == "" {
		t.Fatalf("token: %v %s", err, rec.Body)
	}
	var cookie, authz string
	var signedIn bool
	see := func(h addon.Host, w http.ResponseWriter, r *http.Request) {
		cookie, authz = r.Header.Get("Cookie"), r.Header.Get("Authorization")
		_, signedIn = h.Caller(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}
	probe.serve, dav.serve = see, see
	for _, c := range []struct {
		name, method, path string
		cookie             bool
		authz, wantAuthz   string
	}{
		{"a session", http.MethodGet, "/api/v1/addons/probe/x", true, "", ""},
		{"a bearer token", http.MethodGet, "/api/v1/addons/probe/x", false, "Bearer " + created.Secret, ""},
		{"the drive", "PROPFIND", "/api/v1/addons/webdav/",
			false, "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:"+created.Secret)),
			"Basic " + base64.StdEncoding.EncodeToString([]byte("admin:"+created.Secret))},
	} {
		cookie, authz, signedIn = "", "", false
		var hdr []string
		if c.authz != "" {
			hdr = []string{"Authorization", c.authz}
		}
		var cs []*http.Cookie
		if c.cookie {
			cs = e.admin
		}
		e.want(e.do(c.method, c.path, "", cs, hdr...), http.StatusNoContent)
		if !signedIn || cookie != "" || authz != c.wantAuthz {
			t.Errorf("%s: the addon saw Cookie %q, Authorization %q (signed in: %v); want no cookie, Authorization %q",
				c.name, cookie, authz, signedIn, c.wantAuthz)
		}
	}
}

// An addon's handler gets an allow-list of the request's headers (#297),
// through the real router: those its code and libraries read arrive, the
// others (proxy secrets, the client's address as a proxy says it, the
// setup code, anything else a client adds) do not.
func TestAddonGetsOnlyAllowedHeaders(t *testing.T) {
	probe := &loopSpy{fake: &fake{id: "probe"}}
	e := loopEnv(t, []string{"probe"}, probe)
	var got http.Header
	probe.serve = func(_ addon.Host, w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	}
	forbidden := []string{
		"Proxy-Authorization", "Basic cHJveHk6c2VjcmV0",
		"X-Forwarded-For", "203.0.113.7",
		"X-Real-Ip", "203.0.113.7",
		"X-Setup-Code", "ABCD-EFGH-JKLM",
		"Referer", "http://example.com/",
		"X-Custom-Secret", "s3cret",
	}
	allowed := []string{
		"Depth", "1", "Destination", "/api/v1/addons/webdav/a", "Overwrite", "F",
		"If", "(<urn:uuid:1>)", "Lock-Token", "<urn:uuid:1>", "Timeout", "Second-60",
		"Tus-Resumable", "1.0.0", "Upload-Offset", "42", "Upload-Metadata", "filename YQ==",
		"Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==", "Sec-WebSocket-Version", "13",
		"Upgrade", "websocket", "Connection", "Upgrade",
		"Range", "bytes=0-1", "If-None-Match", `"x"`, "If-Modified-Since", "Mon, 02 Jan 2006 15:04:05 GMT",
		"If-Range", `"x"`, "If-Match", `"x"`,
		"Accept", "application/json", "Accept-Language", "fr", "User-Agent", "probe/1",
		"Origin", "http://example.com", "X-Forwarded-Host", "example.com",
	}
	e.want(e.do(http.MethodGet, "/api/v1/addons/probe/x", "", e.admin, append(slices.Clone(forbidden), allowed...)...),
		http.StatusNoContent)
	for i := 0; i+1 < len(forbidden); i += 2 {
		if v := got.Values(forbidden[i]); len(v) > 0 {
			t.Errorf("the addon got %s: %q", forbidden[i], v)
		}
	}
	for i := 0; i+1 < len(allowed); i += 2 {
		if v := got.Get(allowed[i]); v != allowed[i+1] {
			t.Errorf("the addon got %s %q, want %q", allowed[i], v, allowed[i+1])
		}
	}
	if v := got.Values("Cookie"); len(v) > 0 {
		t.Errorf("the addon got Cookie: %q", v)
	}
}

// The loopback's end, through the real router (#292): it outlives the
// client's cut while the drive's handler runs (the cleanup of a cut PUT
// goes through it), and it ends once the handler returned, whether the
// request's context ended or not.
func TestLoopbackEndsWithTheHandler(t *testing.T) {
	dav := &loopSpy{fake: &fake{id: "webdav"}, caps: []string{addon.CapAPILoopback}}
	e := loopEnv(t, []string{"webdav"}, dav)
	rec := e.do(http.MethodPost, "/api/v1/account/tokens", `{"name":"sync","scope":"read_write"}`, e.admin)
	e.want(rec, http.StatusCreated)
	var created struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Secret == "" {
		t.Fatalf("token: %v %s", err, rec.Body)
	}
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:"+created.Secret))
	spaces := func(rt http.RoundTripper) (int, error) {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://x/api/v1/spaces", nil)
		resp, err := rt.RoundTrip(req)
		if err != nil {
			return 0, err
		}
		_ = resp.Body.Close()
		return resp.StatusCode, nil
	}

	var kept http.RoundTripper
	var duringCut int
	var duringErr error
	ctx, cut := context.WithCancel(t.Context())
	dav.serve = func(h addon.Host, w http.ResponseWriter, r *http.Request) {
		rt, err := h.APIFor(r)
		if err != nil {
			t.Errorf("webdav: %v", err)
			return
		}
		kept = rt
		cut() // the client goes away
		<-r.Context().Done()
		// An end tied to the cut through context.AfterFunc (the old
		// defect, back) runs in a goroutine of its own, after the Done
		// above: the loopback is called once such a function had all the
		// time to run, not before (#297).
		afterCut := make(chan struct{})
		context.AfterFunc(r.Context(), func() { close(afterCut) })
		<-afterCut
		time.Sleep(100 * time.Millisecond)
		duringCut, duringErr = spaces(rt)
		w.WriteHeader(http.StatusNoContent)
	}
	req := httptest.NewRequestWithContext(ctx, "PROPFIND", "/api/v1/addons/webdav/", nil)
	req.Header.Set("Authorization", basic)
	e.h.ServeHTTP(httptest.NewRecorder(), req)
	if duringErr != nil || duringCut != http.StatusOK {
		t.Errorf("after the client's cut, before the handler returned: %d %v, want 200", duringCut, duringErr)
	}
	if code, err := spaces(kept); !errors.Is(err, addon.ErrNoLoopback) {
		t.Errorf("after the handler returned (cut request): %d %v, want ErrNoLoopback", code, err)
	}

	// A request whose context never ends: the loopback still ends with
	// the handler.
	dav.serve = func(h addon.Host, w http.ResponseWriter, r *http.Request) {
		rt, err := h.APIFor(r)
		if err != nil {
			t.Errorf("webdav: %v", err)
			return
		}
		kept = rt
		w.WriteHeader(http.StatusNoContent)
	}
	req = httptest.NewRequestWithContext(context.Background(), "PROPFIND", "/api/v1/addons/webdav/", nil)
	req.Header.Set("Authorization", basic)
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	e.want(rec, http.StatusNoContent)
	if req.Context().Err() != nil {
		t.Fatal("the request's context ended")
	}
	if code, err := spaces(kept); !errors.Is(err, addon.ErrNoLoopback) {
		t.Errorf("after the handler returned (live request): %d %v, want ErrNoLoopback", code, err)
	}

	// A handler that panics ends it too.
	dav.serve = func(h addon.Host, _ http.ResponseWriter, r *http.Request) {
		kept, _ = h.APIFor(r)
		panic("addon bug")
	}
	req = httptest.NewRequestWithContext(context.Background(), "PROPFIND", "/api/v1/addons/webdav/", nil)
	req.Header.Set("Authorization", basic)
	func() {
		defer func() { _ = recover() }()
		e.h.ServeHTTP(httptest.NewRecorder(), req)
	}()
	if kept == nil {
		t.Fatal("no loopback in the panicking handler")
	}
	if code, err := spaces(kept); !errors.Is(err, addon.ErrNoLoopback) {
		t.Errorf("after a panic: %d %v, want ErrNoLoopback", code, err)
	}
}

// A round trip of the loopback started just before the drive's handler
// returned does not outlive it (#297): its context ends with the handler,
// and its answer can no longer be read.
func TestLoopbackInFlightEndsWithTheHandler(t *testing.T) {
	dav := &loopSpy{fake: &fake{id: "webdav"}, caps: []string{addon.CapAPILoopback}}
	e := loopEnv(t, []string{"webdav"}, dav)
	rec := e.do(http.MethodPost, "/api/v1/account/tokens", `{"name":"sync","scope":"read_write"}`, e.admin)
	e.want(rec, http.StatusCreated)
	var created struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Secret == "" {
		t.Fatalf("token: %v %s", err, rec.Body)
	}
	var resp *http.Response
	var rtErr error
	dav.serve = func(h addon.Host, w http.ResponseWriter, r *http.Request) {
		rt, err := h.APIFor(r)
		if err != nil {
			t.Errorf("webdav: %v", err)
			return
		}
		// A context of its own, as the addon's cleanup has: only the end
		// of the handler can end this round trip.
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://x/api/v1/spaces", nil)
		resp, rtErr = rt.RoundTrip(req) //nolint:bodyclose // closed by the test, once the handler returned
		w.WriteHeader(http.StatusNoContent)
	}
	req := httptest.NewRequestWithContext(context.Background(), "PROPFIND", "/api/v1/addons/webdav/", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("admin:"+created.Secret)))
	e.h.ServeHTTP(httptest.NewRecorder(), req)
	if rtErr != nil || resp == nil {
		t.Fatalf("the round trip before the end: %v", rtErr)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the round trip before the end: %d", resp.StatusCode)
	}
	select {
	case <-resp.Request.Context().Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the round trip's context outlived the handler")
	}
	// The pipe of the answer is closed by a function of its own, started by
	// that context's end: wait for it, 5 s at most, with reads of no byte
	// (they take nothing from the answer, and fail once the pipe is closed).
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			if _, err := resp.Body.Read(nil); err != nil {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the answer was still open 5 s after the handler returned")
	}
	if b, err := io.ReadAll(resp.Body); err == nil {
		t.Errorf("the answer was read after the handler returned: %d bytes", len(b))
	}
}

// An addon cannot set a cookie nor clear the site's data on Orrby's origin
// (#297): Set-Cookie and Clear-Site-Data never reach the client, whatever
// way the response starts (WriteHeader, Write, Flush, a copy). Its other
// headers stay, and the core's Content-Security-Policy is there when it
// sets none.
func TestAddonResponseHeaders(t *testing.T) {
	probe := &loopSpy{fake: &fake{id: "probe"}}
	e := loopEnv(t, []string{"probe"}, probe)
	evil := func(w http.ResponseWriter) {
		w.Header().Add("Set-Cookie", "orrby_session=x; Path=/; HttpOnly")
		w.Header().Add("Set-Cookie", "other=y")
		w.Header().Set("Clear-Site-Data", `"cookies"`)
		w.Header().Set("X-Addon", "kept")
		// A key written to the map directly keeps its case: Del misses it.
		w.Header()["set-cookie"] = []string{"orrby_session=z"}
	}
	for _, c := range []struct {
		name  string
		serve func(w http.ResponseWriter)
	}{
		{"WriteHeader", func(w http.ResponseWriter) { w.WriteHeader(http.StatusTeapot) }},
		{"Write", func(w http.ResponseWriter) { _, _ = w.Write([]byte("body")) }},
		{"Flush", func(w http.ResponseWriter) { _ = http.NewResponseController(w).Flush() }},
		{"a copy", func(w http.ResponseWriter) { _, _ = io.Copy(w, strings.NewReader("body")) }},
		// Nothing written: net/http sends the headers once the handler
		// returns, without the addon's writer.
		{"nothing written", func(http.ResponseWriter) {}},
		// A trailer: a key with http.TrailerPrefix, set after the body.
		{"a trailer", func(w http.ResponseWriter) {
			_, _ = w.Write([]byte("body"))
			w.Header().Set(http.TrailerPrefix+"Set-Cookie", "t=1")
			w.Header()[http.TrailerPrefix+"set-cookie"] = []string{"t=2"}
			w.Header()[http.TrailerPrefix+"Clear-Site-Data"] = []string{`"cookies"`}
		}},
	} {
		probe.serve = func(_ addon.Host, w http.ResponseWriter, _ *http.Request) {
			evil(w)
			c.serve(w)
		}
		rec := e.do(http.MethodGet, "/api/v1/addons/probe/x", "", e.admin)
		res := rec.Result()
		h := res.Header
		for k, v := range h {
			if strings.EqualFold(k, "Set-Cookie") || strings.EqualFold(k, "Clear-Site-Data") {
				t.Errorf("%s: the client got %s %q", c.name, k, v)
			}
		}
		for k, v := range res.Trailer {
			if strings.EqualFold(k, "Set-Cookie") || strings.EqualFold(k, "Clear-Site-Data") {
				t.Errorf("%s: the client got the trailer %s %q", c.name, k, v)
			}
		}
		if h.Get("X-Addon") != "kept" {
			t.Errorf("%s: X-Addon is %q, want it kept", c.name, h.Get("X-Addon"))
		}
		if h.Get("Content-Security-Policy") == "" {
			t.Errorf("%s: no Content-Security-Policy from the core", c.name)
		}
	}

	// An addon's own Content-Security-Policy (the devices' sandbox) is kept.
	probe.serve = func(_ addon.Host, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", "sandbox")
		w.WriteHeader(http.StatusNoContent)
	}
	rec := e.do(http.MethodGet, "/api/v1/addons/probe/x", "", e.admin)
	if got := rec.Result().Header.Get("Content-Security-Policy"); got != "sandbox" {
		t.Errorf("the addon's Content-Security-Policy is %q, want sandbox", got)
	}
}

// The writer an addon gets still reaches the connection (#297): a flush
// sends a chunk before the handler returns, and the socket of the devices
// (a Hijack) works, through the real router on a real connection.
func TestAddonResponseKeepsFlushAndHijack(t *testing.T) {
	probe := &loopSpy{fake: &fake{id: "probe"}}
	e := loopEnv(t, []string{"probe"}, probe)
	srv := httptest.NewServer(e.h)
	t.Cleanup(srv.Close)
	get := func(path string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, nil)
		if err != nil {
			return nil, err
		}
		for _, c := range e.admin {
			req.AddCookie(c)
		}
		return http.DefaultClient.Do(req)
	}

	// Flush: the first chunk arrives while the handler still waits.
	release := make(chan struct{})
	probe.serve = func(_ addon.Host, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Set-Cookie", "orrby_session=x")
		_, _ = w.Write([]byte("one;"))
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush: %v", err)
		}
		select {
		case <-release:
		case <-time.After(5 * time.Second):
			t.Error("the client did not read the flushed chunk")
		}
		_, _ = w.Write([]byte("two"))
	}
	resp, err := get("/api/v1/addons/probe/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if v := resp.Header.Values("Set-Cookie"); len(v) > 0 {
		t.Errorf("the client got Set-Cookie %q", v)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(resp.Body, buf); err != nil || string(buf) != "one;" {
		t.Fatalf("the flushed chunk: %q %v", buf, err)
	}
	close(release)
	rest, err := io.ReadAll(resp.Body)
	if err != nil || string(rest) != "two" {
		t.Errorf("the rest: %q %v", rest, err)
	}

	// Hijack: the addon takes the connection and answers on it.
	probe.serve = func(_ addon.Host, w http.ResponseWriter, _ *http.Request) {
		nc, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer func() { _ = nc.Close() }()
		_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 6\r\nX-Socket: yes\r\nConnection: close\r\n\r\nsocket")
		_ = rw.Flush()
	}
	resp2, err := get("/api/v1/addons/probe/socket")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp2.Body.Close() }()
	body, _ := io.ReadAll(resp2.Body)
	if string(body) != "socket" || resp2.Header.Get("X-Socket") != "yes" {
		t.Errorf("hijacked answer: %q %v", body, resp2.Header)
	}
}
