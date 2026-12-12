package api

import (
	"crypto/sha256"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/checkup"
)

// clientIP is the address requests are rate-limited by: the TCP peer, unless
// the peer is a trusted proxy. Then it is the right-most X-Forwarded-For hop
// that is not a trusted proxy (hops to its left can be forged by the client).
// A hop may carry a port ("ip:port", "[ipv6]:port"), as some proxies send.
// A malformed hop stops the walk at the last trusted address.
func clientIP(remoteAddr string, forwardedFor []string, trusted []netip.Prefix) string {
	addr, ok := peerAddr(remoteAddr)
	if !ok {
		return remoteAddr
	}
	if !isTrusted(addr, trusted) {
		return addr.String()
	}

	var hops []string
	for _, v := range forwardedFor {
		hops = append(hops, strings.Split(v, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		hop, ok := peerAddr(strings.TrimSpace(hops[i]))
		if !ok {
			break
		}
		if !isTrusted(hop, trusted) {
			return hop.String()
		}
		addr = hop
	}
	return addr.String()
}

// proxyHeaders are the headers a reverse proxy adds.
var proxyHeaders = []string{"X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host", "X-Real-Ip", "Forwarded"}

// untrustedProxyPeer returns the TCP peer of r when it sent proxy headers
// without being in trusted: a proxy ORRBY_TRUSTED_PROXIES does not list (or a
// client forging them). Orrby then rate-limits by that peer, so every client
// behind it shares its limits.
func untrustedProxyPeer(r *http.Request, trusted []netip.Prefix) (string, bool) {
	sent := false
	for _, h := range proxyHeaders {
		if len(r.Header.Values(h)) > 0 {
			sent = true
			break
		}
	}
	if !sent {
		return "", false
	}
	peer, ok := peerAddr(r.RemoteAddr)
	if !ok || isTrusted(peer, trusted) {
		return "", false
	}
	return peer.String(), true
}

// noteProxyPeer counts the requests with proxy headers from each untrusted
// peer, for the checkup (proxy.trusted). It runs before any authentication,
// so anyone can be counted: the checkup names a peer only past
// checkup.ProxyMinRequests requests (see proxyPeers). A request from a
// trusted proxy clears nothing: the untrusted one may still be in use beside
// it.
func (s *Server) noteProxyPeer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if peer, ok := untrustedProxyPeer(r, s.trusted); ok {
			s.proxyPeers.note(peer, s.now())
		}
		next.ServeHTTP(w, r)
	})
}

// proxyPeersMax bounds the peers proxyPeers tracks: each is a TCP peer, but
// one IPv6 host can use a whole /64.
const proxyPeersMax = 256

// proxyPeers counts, per peer outside ORRBY_TRUSTED_PROXIES, the requests
// that carried proxy headers, and when the last one came. Full, it forgets
// the peer with the fewest requests (the oldest on a tie) for a new one: a
// real proxy, which sends every request, keeps its place against a flood of
// new addresses. The zero value is ready.
type proxyPeers struct {
	mu    sync.Mutex
	peers map[string]*checkup.ProxyPeer
}

func (p *proxyPeers) note(addr string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.peers[addr]; ok {
		e.Requests++
		e.LastSeen = now
		return
	}
	if p.peers == nil {
		p.peers = map[string]*checkup.ProxyPeer{}
	}
	if len(p.peers) >= proxyPeersMax {
		var drop *checkup.ProxyPeer
		for _, e := range p.peers {
			if drop == nil || e.Requests < drop.Requests ||
				(e.Requests == drop.Requests && e.LastSeen.Before(drop.LastSeen)) {
				drop = e
			}
		}
		delete(p.peers, drop.Addr)
	}
	p.peers[addr] = &checkup.ProxyPeer{Addr: addr, Requests: 1, LastSeen: now}
}

// top is the peer with the most requests (the latest seen on a tie), zero if
// none.
func (p *proxyPeers) top() checkup.ProxyPeer {
	p.mu.Lock()
	defer p.mu.Unlock()
	var best checkup.ProxyPeer
	for _, e := range p.peers {
		if e.Requests > best.Requests || (e.Requests == best.Requests && e.LastSeen.After(best.LastSeen)) {
			best = *e
		}
	}
	return best
}

// peerAddr parses a request's RemoteAddr or an X-Forwarded-For hop: "ip:port",
// "[ipv6]:port" or a bare IP.
func peerAddr(remoteAddr string) (netip.Addr, bool) {
	if ap, err := netip.ParseAddrPort(remoteAddr); err == nil {
		return ap.Addr().Unmap().WithZone(""), true
	}
	if a, err := netip.ParseAddr(remoteAddr); err == nil {
		return a.Unmap().WithZone(""), true
	}
	return netip.Addr{}, false
}

// isHTTPS reports whether the client reached Orrby over https: TLS on this
// connection, or "X-Forwarded-Proto: https" from a trusted proxy (anyone else
// can send that header).
func isHTTPS(r *http.Request, trusted []netip.Prefix) bool {
	if r.TLS != nil {
		return true
	}
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		return false
	}
	peer, ok := peerAddr(r.RemoteAddr)
	return ok && isTrusted(peer, trusted)
}

// strictTransport sends Strict-Transport-Security when the request came over
// https (see isHTTPS) or the address in effect, base(), is https, so
// browsers keep to https. base is read on each request (#95): the address
// may change while Orrby runs.
func strictTransport(base func() string, trusted []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(base(), "https://") || isHTTPS(r, trusted) {
				w.Header().Set("Strict-Transport-Security", "max-age=31536000")
			}
			next.ServeHTTP(w, r)
		})
	}
}

func isTrusted(a netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// originAllowed reports whether an unsafe request comes from the app itself:
// its Origin (or, only when Origin is absent, its Referer) must be an http(s)
// URL on base's origin when base (Orrby's address) is set, and the Host
// header is then ignored (a client chooses it). Without base, it must be on
// the request's host. A request with neither Origin nor Referer is refused.
func originAllowed(origin, referer, host, base string) bool {
	src := origin
	if src == "" {
		src = referer
	}
	if src == "" {
		return false
	}
	u, err := url.Parse(src)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return false
	}
	if base != "" {
		b, err := url.Parse(base)
		if err != nil || !strings.EqualFold(u.Host, b.Host) {
			return false
		}
		// Same host, same scheme; or an http base URL reached over https
		// (a TLS proxy in front): an upgrade, never a downgrade.
		return strings.EqualFold(u.Scheme, b.Scheme) || (b.Scheme == "http" && u.Scheme == "https")
	}
	return host != "" && strings.EqualFold(u.Host, host)
}

// SameOrigin reports whether r comes from Orrby's own pages, by the rule
// of checkOrigin: its Origin on the origin of Orrby's address in effect when
// there is one (#95), otherwise on the request's host. That host is the one a proxy forwarded
// (X-Forwarded-Host) only when the peer is one of ORRBY_TRUSTED_PROXIES:
// anyone else can send that header. The addons check a WebSocket upgrade
// with it (Host.SameOrigin): an upgrade is a GET, which checkOrigin lets
// through.
func (s *Server) SameOrigin(r *http.Request) bool {
	host := r.Host
	if fwd := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); fwd != "" {
		if peer, ok := peerAddr(r.RemoteAddr); ok && isTrusted(peer, s.trusted) {
			host, _, _ = strings.Cut(fwd, ",")
			host = strings.TrimSpace(host)
		}
	}
	return originAllowed(r.Header.Get("Origin"), "", host, s.baseURL())
}

// checkOrigin refuses cross-site unsafe requests (CSRF) with 403 forbidden.
// Each refusal goes to warn, which logs one a minute at most (a nil warn
// logs nothing): behind a proxy that does not pass Host, every sign-in is
// refused this way, and the log is the only place that can say why. The
// answer itself never changes. base is Orrby's address in effect, read on
// each unsafe request (#95): a change applies without a restart.
func checkOrigin(base func() string, warn *originWarner) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
			default:
				b := base()
				if !originAllowed(r.Header.Get("Origin"), r.Header.Get("Referer"), r.Host, b) {
					warn.refused(r, b != "")
					// reason tells this refusal from any other 403 forbidden: the
					// code and the message stay as they were (#90).
					writeErrorBody(w, http.StatusForbidden, errorDetail{Code: "forbidden",
						Message: "Cross-origin request refused.", Reason: reasonCrossOrigin})
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// reasonCrossOrigin is the "reason" of the 403 forbidden that checkOrigin
// answers, so that the page can tell it from another forbidden (#90).
const reasonCrossOrigin = "cross_origin"

// originWarnEvery is the least time between two logged refusals of
// checkOrigin, for the whole server: anyone can send a refused request, and
// must not be able to fill the log with them.
const originWarnEvery = time.Minute

// originWarnDue reports whether a refusal at now may be logged, the last
// one logged at last (zero: none yet). Pure.
func originWarnDue(last, now time.Time) bool {
	return last.IsZero() || !now.Before(last.Add(originWarnEvery))
}

// originWarnState is what the warner remembers: when it last logged, and how
// many refusals it has not logged since.
type originWarnState struct {
	last       time.Time
	suppressed int
}

// originWarnStep decides what a refusal at now does: whether it is logged,
// and, if so, how many refusals went unlogged since the previous line (the
// count restarts at 0), else the count grows by one. Pure.
func originWarnStep(st originWarnState, now time.Time) (next originWarnState, logIt bool, suppressed int) {
	if originWarnDue(st.last, now) {
		return originWarnState{last: now}, true, st.suppressed
	}
	st.suppressed++
	return st, false, 0
}

// originWarner logs the refusals of checkOrigin, one every originWarnEvery
// at most. now is the server's clock.
type originWarner struct {
	logger *slog.Logger
	now    func() time.Time

	mu sync.Mutex
	st originWarnState
}

// refused logs a refusal of r; baseSet, whether Orrby had an address then.
func (o *originWarner) refused(r *http.Request, baseSet bool) {
	if o == nil || o.logger == nil {
		return
	}
	now := o.now()
	o.mu.Lock()
	next, due, suppressed := originWarnStep(o.st, now)
	o.st = next
	o.mu.Unlock()
	if !due {
		return
	}
	o.logger.WarnContext(r.Context(), "cross-origin request refused: the address of the page (origin) is not "+
		"the one Orrby received (host); if this is Orrby's own page behind a reverse proxy, set ORRBY_BASE_URL "+
		"to the address in the browser's address bar (not the origin below: the client chooses it), or make the "+
		"proxy pass the Host header unchanged",
		slog.String("origin", requestOrigin(r.Header.Get("Origin"), r.Header.Get("Referer"))),
		slog.String("host", clipLog(r.Host)),
		slog.Bool("base_url_set", baseSet),
		slog.Int("suppressed", suppressed),
		slog.String("path", redactPath(r.URL.Path)))
}

// requestOrigin is what a refused request came from, for the log: the
// scheme and host of its Origin (or, without one, its Referer), never a
// path, a query or credentials. "none" without either, "invalid" when it is
// not a URL with a host; "null" (sent by sandboxed pages) stays "null".
func requestOrigin(origin, referer string) string {
	src := origin
	if src == "" {
		src = referer
	}
	switch src {
	case "":
		return "none"
	case "null":
		return "null"
	}
	u, err := url.Parse(src)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "invalid"
	}
	return clipLog(strings.ToLower(u.Scheme) + "://" + u.Host)
}

// clipLog cuts a value a client chose to 255 bytes, for the log, never in
// the middle of a character.
func clipLog(s string) string {
	if len(s) > 255 {
		return strings.ToValidUTF8(s[:255], "")
	}
	return s
}

// contentSecurityPolicy only lets the page load its own scripts, styles,
// fonts and images. Its requests (connect-src) go to itself, or to blob:
// URLs, data the page made itself: the 3D view loads the textures of a
// glTF that way (owner's decision, 2026-12-05). Inline scripts are refused unless their SHA-256 is listed
// (the app shell's bootstrap script). Inline style attributes are allowed
// (the shell and the UI components set them; they cannot run code), style
// elements are not.
func contentSecurityPolicy(scriptHashes []string) string {
	script := "script-src 'self'"
	for _, h := range scriptHashes {
		script += " '" + h + "'"
	}
	return "default-src 'self'; " + script + "; style-src 'self'; style-src-attr 'unsafe-inline'; " +
		"img-src 'self' data: blob:; font-src 'self'; connect-src 'self' blob:; manifest-src 'self'; object-src 'none'; " +
		"base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
}

var inlineScript = regexp.MustCompile(`(?is)<script(\s[^>]*)?>(.*?)</script>`)

// inlineScriptHashes returns the CSP hashes ('sha256-...') of the inline
// scripts (those without a src attribute) in an HTML page.
func inlineScriptHashes(page []byte) []string {
	var hashes []string
	for _, m := range inlineScript.FindAllSubmatch(page, -1) {
		if strings.Contains(strings.ToLower(string(m[1])), "src=") {
			continue
		}
		sum := sha256.Sum256(m[2])
		hashes = append(hashes, "sha256-"+base64.StdEncoding.EncodeToString(sum[:]))
	}
	return hashes
}
