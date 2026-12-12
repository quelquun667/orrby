package addon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/quelquun667/orrby/internal/addonshare"
)

// CapCalendarSync is the capability of Host.CalendarSync (#68).
const CapCalendarSync = "calendar_sync"

// calendarSyncAddons are the only addons the core hands the sync sources
// to: the CalDAV protocol (owner's decision, 2026-12-06).
var calendarSyncAddons = map[string]bool{"caldav": true}

// CalendarSyncAllowed reports whether the core grants Host.CalendarSync to
// the addon with id id and manifest m: the caldav addon only, declaring
// CapCalendarSync. Pure.
func CalendarSyncAllowed(id string, m Manifest) bool {
	return calendarSyncAddons[id] && m.ID == id && slices.Contains(m.Capabilities, CapCalendarSync)
}

// SyncKind names a collection.
type SyncKind string

// The collections served over CalDAV.
const (
	SyncEvents    SyncKind = "events"    // VEVENT, the Calendar addon
	SyncReminders SyncKind = "reminders" // VTODO, the Reminders addon
)

// SyncItem is one calendar object resource.
type SyncItem struct {
	Href     string // its name, decoded: one path segment
	UID      string
	ETag     string // strong, with its quotes
	Modified time.Time
	Size     int64  // bytes of its text, even when Data is nil
	Data     []byte // the VCALENDAR, kept or generated; nil unless asked
}

// SyncCollectionRef is one collection a person sees (PROPFIND of the home).
type SyncCollectionRef struct {
	Key       string           // "events", "reminders", "e-<id>", "t-<id>"
	Level     addonshare.Level // Owner, Edit or Read
	Owner     UserID
	OwnerName string // the owner's username; "" for one's own
}

// SyncCollection is what a collection says of itself. Name, Colour and
// Order are those the person asking sees: for a shared collection, the
// owner's name and the person's own colour and order.
type SyncCollection struct {
	Token     string // the sync token, also CS:getctag
	Name      string // set by a device; "" for the default
	Colour    string // "#RRGGBBAA" set by a device; ""
	Order     int
	HomeZone  string           // IANA zone of floating times and whole days
	Level     addonshare.Level // what the person asking may do
	OwnerName string           // "" for one's own
}

// SyncRange is a time-range; a zero end is open.
type SyncRange struct{ Start, End time.Time }

// SyncQuery is what the source can filter by an index.
type SyncQuery struct {
	Range *SyncRange // nil: none
	UID   string     // "": none
}

// SyncChange is one change of a collection since a sync token.
type SyncChange struct {
	Href string
	Gone bool     // deleted: answered 404
	Item SyncItem // when not Gone
}

// SyncPut is a PUT of one resource.
type SyncPut struct {
	Href        string
	Body        []byte   // at most calobj.MaxResource bytes
	IfMatch     []string // the ETags of If-Match, "*" for any; nil: none
	IfNoneMatch bool     // If-None-Match: *
}

// SyncPutResult is what a PUT did.
type SyncPutResult struct {
	ETag    string
	Created bool
}

// SyncProps are the collection's properties a device sets (PROPPATCH); a
// nil field is left as it is.
type SyncProps struct {
	Name   *string // "" puts back the default
	Colour *string
	Order  *int
}

// SyncSource is the collections of one kind served over CalDAV (1.9.0: one
// per calendar or list, shared ones included): implemented by the Calendar
// and Reminders addons, reached through Host.CalendarSync. A collection is
// named by its key: "events" or "reminders" for the person's own collection
// of before 1.9.0, "e-<id>" or "t-<id>" for any other.
type SyncSource interface {
	// SyncKind says which kind of collections the source serves: events
	// or reminders.
	SyncKind() SyncKind
	// Collections lists the collections person sees: their own first
	// (legacy first, then by ordering, id), then those shared with them and
	// not hidden (by owner's name, then name, then id). At most 100 in all:
	// their own (50 at most, hidden ones included, which stay served), then
	// the shared ones, cut in that order beyond 100.
	Collections(ctx context.Context, person UserID) ([]SyncCollectionRef, error)
	// Every method below answers ErrSyncNotFound for a key person may not
	// see (None, hidden when shared, another kind, unknown).
	//
	// Collection returns the collection: its name, colour, order, sync
	// token and ctag, and person's level.
	Collection(ctx context.Context, person UserID, key string) (SyncCollection, error)
	// Items calls fn for every item of the collection, with its text when
	// withData is set (PROPFIND at depth 1).
	Items(ctx context.Context, person UserID, key string, withData bool, fn func(SyncItem) error) error
	// Get calls fn for each of hrefs that names an item of the collection
	// (calendar-multiget); a name that names none is left out.
	Get(ctx context.Context, person UserID, key string, hrefs []string, withData bool, fn func(SyncItem) error) error
	// Query calls fn for the collection's items that meet q
	// (calendar-query).
	Query(ctx context.Context, person UserID, key string, q SyncQuery, withData bool, fn func(SyncItem) error) error
	// Changes calls fn for every item changed or deleted since token
	// ("" lists them all), and returns the new token (sync-collection). A
	// token it cannot honour is a *SyncError with valid-sync-token.
	Changes(ctx context.Context, person UserID, key, token string, withData bool, fn func(SyncChange) error) (string, error)
	// Put creates or replaces one resource, under its conditions; a
	// refusal is a *SyncError. Put and Delete refuse a person below Edit
	// with a *SyncError: 403, Code "caldav_read_only", Element
	// "{DAV:}need-privileges", Privilege "bind" (new item),
	// "write-content" (existing) or "unbind" (Delete).
	Put(ctx context.Context, person UserID, key string, p SyncPut) (SyncPutResult, error)
	// Delete removes one resource, as a deletion in the web app does,
	// under the ETags of If-Match when there are some.
	Delete(ctx context.Context, person UserID, key, href string, ifMatch []string) error
	// SetProps keeps what a device sets: for the owner, on the collection;
	// for anyone else, the colour and order in their views, and a name is
	// refused (ErrSyncNameRefused).
	SetProps(ctx context.Context, person UserID, key string, p SyncProps) error
}

// SyncError is a refusal with its precondition: the same fields as
// calobj.Refusal, so that one converts to the other.
type SyncError struct {
	Status  int    // 403, 412, 413, 507
	Code    string // "caldav_uid_conflict", "calendar_too_many"...
	Element string // the precondition, Clark notation: "{urn:ietf:params:xml:ns:caldav}no-uid-conflict"
	Href    string // no-uid-conflict: the other resource's name
	// Privilege is the privilege a need-privileges refusal names: "bind",
	// "write-content" or "unbind" (1.9.0).
	Privilege string
}

// Error is the refusal's code and status, never the resource's content.
func (e *SyncError) Error() string {
	return fmt.Sprintf("addon: calendar object refused: %s (%d)", e.Code, e.Status)
}

// The errors of a SyncSource.
var (
	ErrSyncNotFound     = errors.New("addon: no such calendar object")
	ErrSyncTokenInvalid = errors.New("addon: sync token no longer valid")
	// ErrSyncNameRefused: only the owner renames a collection (1.9.0).
	ErrSyncNameRefused = errors.New("addon: only the owner renames a collection")
)
