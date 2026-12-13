// Package caldav is the calendar sync addon (#68): it serves the Calendar's
// events and the Reminders' to-dos over CalDAV (RFC 4791), for phones and
// desktop clients, under /api/v1/addons/caldav/.
//
// It keeps nothing: no table, no task, nothing in memory between two
// requests. The collections are those of Host.CalendarSync, read again at
// each request, so that a collection whose addon was removed, or whose
// share was taken back, disappears at once. Since 1.9.0 a person has
// several calendars and lists, theirs and those shared with them: each is
// a collection of its own, named by its key (paths.go). The texts, revisions, sync tokens and traces of deletions live in
// the Calendar's and the Reminders' own tables.
//
// The core lets a request in only with the account's username and an API
// token in Basic (never the account's password nor a session cookie),
// refuses a read-only token every method that writes, and limits each token
// to 1,200 requests a minute.
package caldav

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addonshare"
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

	// The heavy requests of each account that run or wait (acquire).
	slotsMu sync.Mutex
	slots   map[addon.UserID]*slots
}

// slots are an account's heavy requests: ch holds one token per request
// that runs, users counts those that run or wait (the entry goes at 0).
type slots struct {
	ch    chan struct{}
	users int
}

// A heavy request (REPORT, PROPFIND below the collection) reads every item
// of a collection and may test each text: an account runs heavyPerAccount
// of them at once; the next waits heavyWait at most, then gets 503 with
// Retry-After. A phone and a computer of the same person sync side by
// side; a loop of one client does not take the server's cores.
const heavyPerAccount = 2

var heavyWait = 30 * time.Second // a variable for the tests

// acquire waits for one of id's heavy slots, while ctx lives and heavyWait
// at most: release frees it, ok is false when none came.
func (a *Addon) acquire(ctx context.Context, id addon.UserID) (release func(), ok bool) {
	a.slotsMu.Lock()
	s := a.slots[id]
	if s == nil {
		if a.slots == nil {
			a.slots = map[addon.UserID]*slots{}
		}
		s = &slots{ch: make(chan struct{}, heavyPerAccount)}
		a.slots[id] = s
	}
	s.users++
	a.slotsMu.Unlock()
	leave := func() {
		a.slotsMu.Lock()
		if s.users--; s.users == 0 {
			delete(a.slots, id)
		}
		a.slotsMu.Unlock()
	}
	t := time.NewTimer(heavyWait)
	defer t.Stop()
	select {
	case s.ch <- struct{}{}:
		return func() { <-s.ch; leave() }, true
	case <-ctx.Done():
	case <-t.C:
	}
	leave()
	return nil, false
}

// heavy reports whether r reads a whole collection: a REPORT, or a PROPFIND
// whose Depth is not 0 (an absent one is 1). Pure.
func heavy(r *http.Request) bool {
	return r.Method == "REPORT" || r.Method == "PROPFIND" && strings.TrimSpace(r.Header.Get("Depth")) != "0"
}

// served reports whether the addon serves method somewhere; any other is
// 405 on every address of one's own (MKCALENDAR on a new collection's
// address, where Apple and Thunderbird make a calendar). Pure.
func served(method string) bool {
	switch method {
	case http.MethodOptions, http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete,
		"PROPFIND", "PROPPATCH", "REPORT":
		return true
	}
	return false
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
	// col is the target's collection, with the person's level, once open
	// read it (opened).
	col    addon.SyncCollection
	opened bool
	w      http.ResponseWriter
	r      *http.Request
}

// key names the target's collection to its source: the path's segment,
// "events", "reminders", "e-<id>" or "t-<id>".
func (c *call) key() string { return c.t.key }

// collHref and itemHref are the addresses of the call's collection and of
// its item ("" when the target is not an item).
func (c *call) collHref() string { return collectionHref(c.t.owner, c.t.key) }

func (c *call) itemHref() string {
	if c.t.kind != targetItem {
		return ""
	}
	return c.t.href()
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
	if err == nil && t.kind != targetRoot && t.owner != who.ID {
		writeError(w, errNotFound)
		return
	}
	if !served(r.Method) {
		w.Header().Set("Allow", allowed)
		writeError(w, errMethod)
		return
	}
	if err != nil {
		writeError(w, errNotFound)
		return
	}
	c := &call{h: h, who: who, t: t, w: w, r: r}
	if t.kind == targetCollection || t.kind == targetItem {
		src, err := sourceOf(r.Context(), h, who.ID, t.syncKind())
		if err != nil {
			h.Logger().ErrorContext(r.Context(), "caldav: the collections of an account", "error", err.Error())
			writeError(w, errInternal)
			return
		}
		if c.src = src; c.src == nil {
			writeError(w, errNotFound)
			return
		}
	}
	if heavy(r) {
		release, ok := a.acquire(r.Context(), who.ID)
		if !ok {
			if r.Context().Err() == nil {
				w.Header().Set("Retry-After", "5")
				writeError(w, errBusy)
			}
			return
		}
		defer release()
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
// addon does not run now or is closed to the account owner (#78): its
// collection then answers as one whose addon is not added.
func sourceOf(ctx context.Context, h addon.Host, owner addon.UserID, kind addon.SyncKind) (addon.SyncSource, error) {
	// One kind asked: the rule of this collection's component only, the
	// other source's is not read (#78, "Cost").
	list, err := h.CalendarSyncFor(ctx, owner, kind)
	if err != nil {
		return nil, err
	}
	for _, s := range list {
		if s.SyncKind() == kind {
			return s, nil
		}
	}
	return nil, nil
}

// load reads the call's collection and the person's level (1.9.0), once:
// at each request, so that a share taken back or lowered counts at the next
// one; after the request's XML is read, so that a hostile body costs no
// read of a source. A key the person may not see is addon.ErrSyncNotFound.
func (c *call) load() error {
	if c.opened {
		return nil
	}
	col, err := c.src.Collection(c.r.Context(), c.who.ID, c.t.key)
	if err != nil {
		return err
	}
	if !oneAddress(c.t.key, col) {
		return addon.ErrSyncNotFound
	}
	c.col, c.opened = col, true
	return nil
}

// open is load, answering its error: false when it did.
func (c *call) open() bool {
	if err := c.load(); err != nil {
		c.fail(err, false)
		return false
	}
	return true
}

// oneAddress reports whether col, read under key, is served there: one's
// own collection of before 1.9.0 only under "events" or "reminders", never
// also under "e-<id>" or "t-<id>", so that a device never shows it twice.
// Its token names it by the kind ("events"), whatever key asked. Pure.
func oneAddress(key string, col addon.SyncCollection) bool {
	if key == string(addon.SyncEvents) || key == string(addon.SyncReminders) || col.Level != addonshare.Owner {
		return true
	}
	// The token's key, read without the rest: a source's generation and
	// epoch are its own business.
	rest, _ := strings.CutPrefix(col.Token, tokenPrefix)
	k, _, _ := strings.Cut(rest, ":")
	return k != string(addon.SyncEvents) && k != string(addon.SyncReminders)
}

// tokenPrefix starts every sync token (calobj.Token).
const tokenPrefix = "urn:orrby:sync:" //nolint:gosec // G101: a URN, not a secret

// fail answers err, a refusal or an error of a source, unless the answer
// already started: then the connection is cut, so that a client never takes
// a cut multistatus for a whole one.
func (c *call) fail(err error, started bool) {
	if started {
		// A source removed during the answer is not an error of Orrby.
		if c.r.Context().Err() == nil && !errors.Is(err, addon.ErrStopped) {
			c.h.Logger().WarnContext(c.r.Context(), "caldav: answer cut", "error", err.Error())
		}
		panic(http.ErrAbortHandler)
	}
	if c.r.Context().Err() != nil {
		return
	}
	if e := asDAVError(err, c.collHref(), c.itemHref()); e != nil {
		writeError(c.w, e)
		return
	}
	c.h.Logger().ErrorContext(c.r.Context(), "caldav: request failed", "method", c.r.Method, "error", err.Error())
	writeError(c.w, errInternal)
}
