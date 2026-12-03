package api

import (
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

// #279: WebDAV, as the core sees it. The webdav addon serves the drive under
// davAddonPath; the core only (1) routes WebDAV's methods to it, (2) reads
// its Basic authentication, a username and an API token as the password,
// and nothing else on that address, and (3) gives it a loopback to the
// API (Server.LoopbackFor), through which every file operation of a drive
// goes through the same routes, checks and rules as the web app's.

// davAddonPath is the address of the drive: the routes of the webdav addon.
const davAddonPath = "/api/v1/addons/webdav"

// davMethods are WebDAV's methods (RFC 4918) besides HTTP's. chi answers 405
// to a method it does not know before any route or middleware: they are
// registered once, before any router is built, so that they reach the
// token checks (loadAPIToken) and then the addon's handler.
var davMethods = []string{"PROPFIND", "PROPPATCH", "MKCOL", "COPY", "MOVE", "LOCK", "UNLOCK"}

func init() {
	for _, m := range davMethods {
		chi.RegisterMethod(m)
	}
}

// davRealm is the challenge of a 401 on the drive's address, so that a
// WebDAV client asks for the username and the token.
const davRealm = `Basic realm="Orrby", charset="UTF-8"`

// isDAVPath reports whether p, a request's decoded path, is the drive's
// address: exactly the addon's prefix, or under it, and clean (no dot
// segment nor doubled slash, which serveAddon refuses anyway). Pure.
func isDAVPath(p string) bool {
	if !cleanPath(p) {
		return false
	}
	return p == davAddonPath || strings.HasPrefix(p, davAddonPath+"/")
}

// davBasicToken returns the username and the token of an `Authorization:
// Basic` value whose password is an API token (`orrby_…`). The scheme is
// case-insensitive (RFC 9110); the username may be empty here and is
// checked against the token's person by loadAPIToken. Pure.
func davBasicToken(v string) (user, token string, ok bool) {
	scheme, enc, found := strings.Cut(v, " ")
	if !found || !strings.EqualFold(scheme, "Basic") {
		return "", "", false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(enc))
	if err != nil {
		return "", "", false
	}
	user, token, found = strings.Cut(string(raw), ":")
	if !found || !strings.HasPrefix(token, apiTokenPrefix) {
		return "", "", false
	}
	return user, token, true
}

// davUserMatches reports whether the username a WebDAV client sent is the
// token's person's (owner's decision, 2026-11-25: a token used with another
// person's name is refused). The sent name is lowercased, as the sign-in
// does (usernames are kept in lowercase). Pure.
func davUserMatches(sent, username string) bool {
	return sent != "" && strings.ToLower(sent) == username
}

// davChallenge adds the Basic challenge to a 401 answer.
type davChallenge struct{ http.ResponseWriter }

func (d davChallenge) WriteHeader(code int) {
	if code == http.StatusUnauthorized {
		d.Header().Set("WWW-Authenticate", davRealm)
	}
	d.ResponseWriter.WriteHeader(code)
}

func (d davChallenge) Unwrap() http.ResponseWriter { return d.ResponseWriter }

// loopbackHandler returns the server's own handler (the one Handler built
// last), which LoopbackFor serves: nil before Handler is called.
func (s *Server) loopbackHandler() http.Handler {
	h := s.loopback.Load()
	if h == nil {
		return nil
	}
	return *h
}
