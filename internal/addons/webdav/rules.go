package webdav

import (
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"
)

// The rules of the drive, pure functions tested without a server.

// Prefix is the drive's address: the core mounts the addon's handler there
// (/api/v1/addons/<id>/) and reads its Basic authentication on it.
const Prefix = "/api/v1/addons/" + ID

// maxXMLBody bounds the XML body of PROPFIND, PROPPATCH and LOCK: a few
// properties take a few hundred bytes; 64 KiB leaves room for any client
// and none for a body made to fill the memory.
const maxXMLBody = 64 << 10

// maxLockTimeout is the longest a lock lives without a refresh. Clients
// refresh their locks (Windows asks for an hour, macOS for ten minutes); an
// infinite lock is given this much.
const maxLockTimeout = time.Hour

// maxLocksPerPerson bounds the locks a person holds at once (in memory).
const maxLocksPerPerson = 1000

// maxLocksTotal bounds the locks of the whole server at once, all people
// together (owner's decision, 2026-11-25): beyond, a LOCK is refused as
// locked, whoever asks.
const maxLocksTotal = 10000

// maxLockOwner bounds the owner XML a lock keeps and sends back (Windows,
// macOS and davfs2 send a few dozen bytes). A longer one is not kept at
// all: cut in the middle, it would be broken XML in the LOCK answer.
const maxLockOwner = 1 << 10

// maxOps bounds the calls to the API that one WebDAV request makes (a COPY
// of a large folder): beyond, the request is refused, as a PROPFIND of
// infinite depth is.
const maxOps = 20000

// segments splits a clean drive path ("/Space/a/b") into its names; the
// root is nil. Pure.
func segments(p string) []string {
	p = strings.Trim(path.Clean("/"+p), "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// propfindDepth returns the Depth a PROPFIND is served with: 0 or 1 as
// asked, 1 when the header is absent (RFC 4918 reads it as infinity, which
// is refused), and ok false for infinity or anything else, answered 403
// propfind-finite-depth: a request never walks a whole space. Pure.
func propfindDepth(h string) (depth string, ok bool) {
	switch strings.TrimSpace(h) {
	case "0":
		return "0", true
	case "1", "":
		return "1", true
	}
	return "", false
}

// rootRefused reports whether method on the drive path p (and dst, the
// destination of a COPY or MOVE) touches the root or a space itself: the
// root lists the spaces, and a space is never created, deleted, renamed,
// moved, overwritten or written into as a file through the drive. A
// space may be read and copied into a folder. Pure.
func rootRefused(method, p, dst string) bool {
	in := len(segments(p))
	switch method {
	case http.MethodPut, http.MethodDelete, "MKCOL", "MOVE":
		if in < 2 {
			return true
		}
	}
	if method == "COPY" || method == "MOVE" {
		return len(segments(dst)) < 2
	}
	return false
}

// sameSpace reports whether two drive paths are in the same space: their
// first names are the same. There is no move between spaces in v0.6
// (owner's decision, 2026-11-25): such a MOVE answers 502. Pure.
func sameSpace(src, dst string) bool {
	a, b := segments(src), segments(dst)
	return len(a) > 0 && len(b) > 0 && a[0] == b[0]
}

// destination returns the drive path of a COPY or MOVE's Destination
// header (an absolute URL or a path), without the prefix; ok is false when
// it is not under the drive. Pure.
func destination(h string) (string, bool) {
	u, err := url.Parse(h)
	if err != nil || h == "" {
		return "", false
	}
	p := path.Clean("/" + u.Path)
	if p != Prefix && !strings.HasPrefix(p, Prefix+"/") {
		return "", false
	}
	return path.Clean("/" + strings.TrimPrefix(p, Prefix)), true
}

// lockTimeout returns how long a lock asked for d lives: d, at most
// maxLockTimeout, which is also what an infinite (d <= 0) lock gets. Pure.
func lockTimeout(d time.Duration) time.Duration {
	if d <= 0 || d > maxLockTimeout {
		return maxLockTimeout
	}
	return d
}

// davStatus is the status a WebDAV client gets for a refusal of the API
// (its status and code): a full quota or disk is 507 Insufficient Storage
// (RFC 4918), a name or a type the API refuses is 403 or 415, and the
// rest keeps the API's status. Pure.
func davStatus(status int, code string) int {
	switch {
	case status == http.StatusRequestEntityTooLarge, code == "quota_exceeded", code == "disk_full":
		return http.StatusInsufficientStorage
	case status == http.StatusUnprocessableEntity:
		return http.StatusForbidden
	case status >= 400 && status <= 599:
		return status
	}
	return http.StatusInternalServerError
}

// sameName reports whether a name the client sent is a node's name: compared
// in Unicode's composed form (NFC), as macOS sends decomposed names. Pure.
func sameName(sent, name string) bool {
	return norm.NFC.String(sent) == norm.NFC.String(name)
}

// spaceNames returns the name each space is shown under at the root: its
// own, with "/" (which a path cannot carry) replaced, and its id added in
// parentheses when two spaces would have the same name. Pure.
func spaceNames(spaces []space) []string {
	out := make([]string, len(spaces))
	seen := map[string]int{}
	for i, s := range spaces {
		out[i] = strings.ReplaceAll(strings.TrimSpace(s.Name), "/", "-")
		if out[i] == "" || out[i] == "." || out[i] == ".." {
			out[i] = "space"
		}
		seen[norm.NFC.String(out[i])]++
	}
	for i, s := range spaces {
		if seen[norm.NFC.String(out[i])] > 1 {
			out[i] += " (" + strconv.FormatInt(s.ID, 10) + ")"
		}
	}
	return out
}
