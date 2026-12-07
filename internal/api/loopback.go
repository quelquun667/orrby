package api

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/quelquun667/orrby/internal/addon"
)

// #279: the loopback of the webdav addon (Host.APIFor), bound to the
// request it serves. The addon never chooses who calls the API, from which
// address, nor any header that decides a check: the core recorded them
// when it let the WebDAV request in (loadAPIToken), and sets them on every
// request of the loopback.

// davOrigin is what loadAPIToken recorded of a WebDAV request it let in
// with an API token in Basic: the token, already checked, and the client
// as the network showed it.
type davOrigin struct {
	secret     string
	remoteAddr string
	host       string
	tls        *tls.ConnectionState
	header     http.Header // forwardedHeaders only
	// ended is set once the request's handler returned (loadAPIToken): the
	// loopback ends there, not when the client goes away, so that a
	// handler cleaning up after a cut PUT (deleting its upload, giving its
	// reserved room back) still reaches the API (#292).
	ended atomic.Bool
	// done ends with ended, and cancels the round trips still running
	// then: one started just before the handler returned does not outlive
	// it (#297).
	done context.Context
	stop context.CancelFunc
}

// end ends the loopbacks bound to the request: the core calls it once the
// request's handler returned. New round trips are refused, and those still
// running are cancelled.
func (o *davOrigin) end() {
	o.ended.Store(true)
	o.stop()
}

// forwardedHeaders are the headers the API reads of the client (its address
// behind a declared proxy, its scheme, its agent): those of the WebDAV
// request, never the addon's.
var forwardedHeaders = []string{"X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host", "X-Real-Ip", "Forwarded", "User-Agent"}

// loopbackHeaders are the only headers of the addon's request that reach
// the API: those of the content and of the tus protocol. Cookie, Origin,
// Referer, Authorization, X-HTTP-Method-Override and every other are
// dropped.
var loopbackHeaders = []string{
	"Accept", "Content-Type", "Range",
	"If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since", "If-Range",
	"Tus-Resumable", "Upload-Length", "Upload-Offset", "Upload-Metadata", "Upload-Defer-Length",
}

// newDAVOrigin records r, a request let in with the token secret in Basic
// on the drive's address: the calendar sync's has no loopback (#68).
func newDAVOrigin(r *http.Request, secret string) *davOrigin {
	o := &davOrigin{secret: secret, remoteAddr: r.RemoteAddr, host: r.Host, header: http.Header{}}
	// Not r's context: the loopback outlives the client's cut (#292).
	o.done, o.stop = context.WithCancel(context.Background())
	if r.TLS != nil {
		t := *r.TLS
		o.tls = &t
	}
	for _, k := range forwardedHeaders {
		if v := r.Header.Values(k); len(v) > 0 {
			o.header[k] = slices.Clone(v)
		}
	}
	return o
}

// loopbackRouteAllowed reports whether the loopback may reach the path p:
// a clean path under /api/v1/, outside the areas a token never reaches
// (the administration, the account, the sign-in, the setup) and outside
// the addons (no addon is reached through another's loopback, nor the
// drive through its own). Pure.
func loopbackRouteAllowed(p string) bool {
	if !cleanPath(p) || !strings.HasPrefix(p, "/api/v1/") {
		return false
	}
	rest := strings.TrimPrefix(p, "/api/v1")
	for _, area := range append(slices.Clone(tokenRefusedPrefixes), "/addons") {
		if rest == area || strings.HasPrefix(rest, area+"/") {
			return false
		}
	}
	return true
}

// LoopbackFor is the core's side of Host.APIFor: a transport to the API
// bound to r, a WebDAV request that loadAPIToken let in with an API token
// in Basic. Any other request gets addon.ErrNoLoopback; addon.ErrNoAPI
// before Handler is called. The addon host grants it to the webdav addon
// only (addon.LoopbackAllowed).
func (s *Server) LoopbackFor(r *http.Request) (http.RoundTripper, error) {
	sess, _ := r.Context().Value(sessionKey{}).(*session)
	if sess == nil || !sess.apiToken || sess.dav == nil {
		return nil, addon.ErrNoLoopback
	}
	h := s.loopbackHandler()
	if h == nil {
		return nil, addon.ErrNoAPI
	}
	return &boundLoopback{next: addon.HandlerTransport(h), o: sess.dav}, nil
}

// boundLoopback rebuilds each request of the addon: its method, path,
// query, body and content headers; and from the recorded origin, the
// token as a bearer, the client's address, TLS, Host and forwarded
// headers. It ends once the handler of the request it is bound to returned
// (davOrigin.ended), whether the client is still there or not: the
// request's context ends with a cut, and the addon cleans up after a cut
// with requests of a context of its own (#292). A round trip still running
// then is cancelled (#297).
type boundLoopback struct {
	next http.RoundTripper
	o    *davOrigin
}

func (b *boundLoopback) RoundTrip(req *http.Request) (*http.Response, error) {
	if b.o.ended.Load() || req.URL == nil ||
		!loopbackRouteAllowed(req.URL.Path) || !loopbackRouteAllowed(req.URL.EscapedPath()) {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, addon.ErrNoLoopback
	}
	// The caller's context, cancelled too once the handler of the bound
	// request returned (#297): a round trip started just before does not
	// outlive it. Released with the response's body.
	ctx, cancel := context.WithCancel(req.Context())
	unbind := context.AfterFunc(b.o.done, cancel)
	release := func() { unbind(); cancel() }
	u := &url.URL{Scheme: "http", Host: b.o.host, Path: req.URL.Path, RawPath: req.URL.RawPath, RawQuery: req.URL.RawQuery}
	out := (&http.Request{
		Method: req.Method, URL: u, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{}, Body: req.Body, ContentLength: req.ContentLength,
		Host: b.o.host, RemoteAddr: b.o.remoteAddr, TLS: b.o.tls,
	}).WithContext(ctx)
	for _, k := range loopbackHeaders {
		if v := req.Header.Values(k); len(v) > 0 {
			out.Header[k] = slices.Clone(v)
		}
	}
	for k, v := range b.o.header {
		out.Header[k] = slices.Clone(v)
	}
	out.Header.Set("Authorization", "Bearer "+b.o.secret)
	resp, err := b.next.RoundTrip(out)
	if err != nil {
		release()
		return nil, err
	}
	resp.Body = &releasingBody{ReadCloser: resp.Body, release: release}
	return resp, nil
}

// releasingBody is the body of a loopback's response: closing it releases
// the context of its round trip.
type releasingBody struct {
	io.ReadCloser
	once    sync.Once
	release func()
}

func (b *releasingBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.release)
	return err
}
