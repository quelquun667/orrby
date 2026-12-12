package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// The names of Orrby's own cookies (#329): the session, the SSO sign-in in
// flight and the known device.
//
// Over https (secureCookies), each is named with the __Host- prefix, with
// Path=/ and no Domain, which the prefix requires: a browser then refuses
// a cookie of that name set by a neighbouring domain, or for a narrower
// path, so a site on a sibling domain cannot plant its own session for one
// path of Orrby (the uploads', say) and have it win over the person's. Over
// plain http, where the prefix is impossible (it requires Secure), the
// names and paths stay as they were.
//
// TODO(#329, 2026-11-28): over https the old names are still read for one
// version, so the upgrade signs nobody out (cookieValue), and they are
// cleared wherever they are found. Remove that reading and that clearing in
// the version after 1.0: by then every browser holds the __Host- names.

// hostPrefix is the cookie name prefix of a host-only, Secure, Path=/ cookie.
const hostPrefix = "__Host-"

// secureCookies reports whether the cookies of r are set Secure: over https
// (TLS, or a trusted TLS proxy, see isHTTPS) or when Orrby's address in
// effect is https (#95: read on each request); not for a plain-HTTP LAN
// install, where browsers would drop them.
func (s *Server) secureCookies(r *http.Request) bool {
	return isHTTPS(r, s.trusted) || strings.HasPrefix(s.baseURL(), "https://")
}

// cookieName is the name of cookie name: under the __Host- prefix when
// secure.
func cookieName(name string, secure bool) string {
	if secure {
		return hostPrefix + name
	}
	return name
}

// cookieValue returns the value of cookie name that r carries ("" if
// none), and whether it came under the old name over https (legacy), which
// the caller then sets again under the __Host- name. Pure.
//
// Over https the __Host- name comes first: once a cookie of that name is
// sent, the old name is never read. Without it, the old name counts only
// when it is sent once: a browser also sends the cookies of that name a
// neighbouring domain set, or set for a longer path (sent first), and none
// of them may pass for the person's. Over http, the old name only, the
// first one sent (r.Cookie), as before.
func cookieValue(r *http.Request, name string, secure bool) (value string, legacy bool) {
	if !secure {
		if c, err := r.Cookie(name); err == nil {
			return c.Value, false
		}
		return "", false
	}
	if host := r.CookiesNamed(hostPrefix + name); len(host) > 0 {
		return host[0].Value, false
	}
	var found []string
	for _, c := range r.CookiesNamed(name) {
		if c.Value != "" {
			found = append(found, c.Value)
		}
	}
	if len(found) != 1 {
		return "", false
	}
	return found[0], true
}

// currentCookieValue returns the value of cookie name that r carries under
// its current name only ("" if none): over https the __Host- one, the old
// name never read; over http the old name, the first one sent. For the SSO
// sign-in in flight (#329): its cookie lives 10 minutes, so no transition
// is worth a planted one; a sign-in started just before the upgrade starts
// again. Pure.
func currentCookieValue(r *http.Request, name string, secure bool) string {
	if c, err := r.Cookie(cookieName(name, secure)); err == nil {
		return c.Value
	}
	return ""
}

// adoptLegacySession reports whether a session created at createdAt (Unix
// seconds) and sent under the cookie's old name over https is set again
// under the __Host- name (#329): only when it was opened before since, the
// first start of the version that names the cookies __Host- (hostCookiesSinceKey).
// A later one was issued under __Host- already, so a cookie of the old name
// that holds it was planted (a sibling domain, an http page on the same
// network): it is refused. Pure.
func adoptLegacySession(createdAt, since int64) bool {
	return createdAt < since
}

// newCookie is cookie name with value, HttpOnly and SameSite Lax: over
// https under the __Host- name, Secure, at Path=/; over http under its
// name at path (an old cookie's path, or "/").
func (s *Server) newCookie(r *http.Request, name, path, value string) *http.Cookie {
	secure := s.secureCookies(r)
	c := &http.Cookie{ //nolint:gosec // Secure depends on the deployment, see secureCookies
		Name:     cookieName(name, secure),
		Value:    value,
		Path:     path,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	}
	if secure {
		c.Path = "/" // required by the prefix, with no Domain
	}
	return c
}

// clearLegacy clears the cookie under the old name and its old path over
// https, where the __Host- name replaces it, wherever the cookie is set or
// cleared: only when r carries one of the old name. Same host in http and
// in https (a direct port and a TLS proxy): an https answer that was not
// sent the old cookie leaves the http tab's session alone.
func (s *Server) clearLegacy(w http.ResponseWriter, r *http.Request, name, path string) {
	if !s.secureCookies(r) || len(r.CookiesNamed(name)) == 0 {
		return
	}
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // a deletion: no value to protect
		Name: name, Value: "", Path: path, MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: true,
	})
}

// clearCookie clears cookie name under both names: the current one, and
// the old one at its old path (clearLegacy).
func (s *Server) clearCookie(w http.ResponseWriter, r *http.Request, name, path string) {
	c := s.newCookie(r, name, path, "") //nolint:gosec // Secure depends on the deployment, see secureCookies
	c.MaxAge = -1
	http.SetCookie(w, c)
	s.clearLegacy(w, r, name, path)
}

// hostCookiesSinceKey is the settings row that keeps the first start of the
// version that names the cookies __Host- over https (#329), in Unix
// seconds: written once, never changed after.
const hostCookiesSinceKey = "host_cookies_since"

// recordHostCookiesSince keeps now under hostCookiesSinceKey unless a
// start wrote it before, and returns the value kept.
func recordHostCookiesSince(ctx context.Context, db *sql.DB, now int64) (int64, error) {
	if _, err := db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO NOTHING`,
		hostCookiesSinceKey, strconv.FormatInt(now, 10)); err != nil {
		return 0, err
	}
	var v string
	if err := db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, hostCookiesSinceKey).Scan(&v); err != nil {
		return 0, err
	}
	since, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s = %q: %w", hostCookiesSinceKey, v, err)
	}
	return since, nil
}
