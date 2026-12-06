// Package caldav is the calendar sync addon (#68): it serves the Calendar's
// events and the Reminders' to-dos over CalDAV (RFC 4791), for phones and
// desktop clients, under /api/v1/addons/caldav/.
//
// It keeps nothing: no table, no task, nothing in memory between two
// requests. The collections are those of Host.CalendarSync, read again at
// each request, so that a collection whose addon was removed disappears at
// once. The texts, revisions, sync tokens and traces of deletions live in
// the Calendar's and the Reminders' own tables.
//
// The core lets a request in only with the account's username and an API
// token in Basic (never the account's password nor a session cookie),
// refuses a read-only token every method that writes, and limits each token
// to 1,200 requests a minute.
package caldav

import (
	"context"
	"io/fs"
	"net/http"
	"sync"

	"github.com/quelquun667/orrby/internal/addon"
)

// ID is the addon's id.
const ID = "caldav"

// realm is the Basic challenge, the same as the core's (api.davRealm).
const realm = `Basic realm="Orrby", charset="UTF-8"`

// allowed is the Allow header of every answer that names the methods.
const allowed = "OPTIONS, GET, HEAD, PUT, DELETE, PROPFIND, PROPPATCH, REPORT"

// Addon is the calendar sync addon.
type Addon struct {
	mu   sync.Mutex
	host addon.Host
}

// New returns the addon, not started.
func New() *Addon { return &Addon{} }

var (
	_ addon.Addon  = (*Addon)(nil)
	_ addon.Router = (*Addon)(nil)
)

// Manifest describes the addon: it needs the Calendar or the Reminders (at
// least one) and the sources of Host.CalendarSync; it costs nothing at rest.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_caldav_name",
		DescriptionKey: "addon_caldav_description",
		Version:        "0.1.0",
		RequiresAny:    []string{"calendar", "reminders"},
		Capabilities:   []string{addon.CapCalendarSync},
	}
}

// Migrations is nil: the addon has no table.
func (a *Addon) Migrations() fs.FS { return nil }

// Start keeps the host.
func (a *Addon) Start(_ context.Context, h addon.Host) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host = h
	return nil
}

// Stop forgets the host.
func (a *Addon) Stop(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host = nil
	return nil
}

func (a *Addon) running() addon.Host {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.host
}

// Handler serves CalDAV, the path without the addon's prefix.
func (a *Addon) Handler() http.Handler { return http.HandlerFunc(a.serve) }

// call is one request, once its person and its target are known.
type call struct {
	h   addon.Host
	who addon.Account
	t   target
	src addon.SyncSource // a collection or an item: its collection's source
	w   http.ResponseWriter
	r   *http.Request
}

func (a *Addon) serve(w http.ResponseWriter, r *http.Request) {
	h := a.running()
	if h == nil {
		writeError(w, errStopped)
		return
	}
	// The core lets only an API token in on this address; a session (the
	// web app) never reaches the calendars this way.
	who, ok := h.Caller(r.Context())
	if !ok || !who.ByToken {
		w.Header().Set("WWW-Authenticate", realm)
		writeError(w, errUnauthenticated)
		return
	}
	t, err := parsePath(r.URL.Path)
	// Anyone else's address is 404, never 403, whatever the method.
	if err != nil || (t.kind != targetRoot && t.owner != who.ID) {
		writeError(w, errNotFound)
		return
	}
	c := &call{h: h, who: who, t: t, w: w, r: r}
	if t.kind == targetCollection || t.kind == targetItem {
		if c.src = sourceOf(h, t.coll); c.src == nil {
			writeError(w, errNotFound)
			return
		}
	}
	switch r.Method {
	case http.MethodOptions:
		w.Header().Set("DAV", "1, 3, calendar-access")
		w.Header().Set("Allow", allowed)
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
	case "PROPFIND":
		r.Body = http.MaxBytesReader(w, r.Body, maxXMLBody)
		c.propfind()
	case "PROPPATCH":
		r.Body = http.MaxBytesReader(w, r.Body, maxXMLBody)
		c.proppatch()
	case "REPORT":
		r.Body = http.MaxBytesReader(w, r.Body, maxXMLBody)
		c.report()
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete:
		if t.kind != targetItem {
			w.Header().Set("Allow", "OPTIONS, PROPFIND, PROPPATCH, REPORT")
			writeError(w, errMethod)
			return
		}
		switch r.Method {
		case http.MethodPut:
			c.put()
		case http.MethodDelete:
			c.delete()
		default:
			c.get()
		}
	default:
		w.Header().Set("Allow", allowed)
		writeError(w, errMethod)
	}
}

// sourceOf returns the running source of the collection kind, nil when its
// addon does not run now.
func sourceOf(h addon.Host, kind addon.SyncKind) addon.SyncSource {
	for _, s := range h.CalendarSync() {
		if s.SyncKind() == kind {
			return s
		}
	}
	return nil
}

// fail answers err, a refusal or an error of a source, unless the answer
// already started: then the connection is cut, so that a client never takes
// a cut multistatus for a whole one.
func (c *call) fail(err error, started bool) {
	if started {
		if c.r.Context().Err() == nil {
			c.h.Logger().WarnContext(c.r.Context(), "caldav: answer cut", "error", err.Error())
		}
		panic(http.ErrAbortHandler)
	}
	if c.r.Context().Err() != nil {
		return
	}
	if e := asDAVError(err, collectionHref(c.t.owner, c.t.coll)); e != nil {
		writeError(c.w, e)
		return
	}
	c.h.Logger().ErrorContext(c.r.Context(), "caldav: request failed", "method", c.r.Method, "error", err.Error())
	writeError(c.w, errInternal)
}
