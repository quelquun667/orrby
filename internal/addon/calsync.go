package addon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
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

// SyncCollection is what a collection says of itself.
type SyncCollection struct {
	Token    string // the sync token, also CS:getctag
	Name     string // set by a device; "" for the default
	Colour   string // "#RRGGBBAA" set by a device; ""
	Order    int
	HomeZone string // IANA zone of floating times and whole days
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

// SyncSource is a collection served over CalDAV: implemented by the
// Calendar and Reminders addons, reached through Host.CalendarSync.
type SyncSource interface {
	// SyncKind says which collection the source serves: events or
	// reminders.
	SyncKind() SyncKind
	// Collection returns the owner's collection: its name, colour, order,
	// sync token and ctag.
	Collection(ctx context.Context, owner UserID) (SyncCollection, error)
	// Items calls fn for every item of the owner's collection, with its
	// text when withData is set (PROPFIND at depth 1).
	Items(ctx context.Context, owner UserID, withData bool, fn func(SyncItem) error) error
	// Get calls fn for each of hrefs that names an item of the owner
	// (calendar-multiget); a name that names none is left out.
	Get(ctx context.Context, owner UserID, hrefs []string, withData bool, fn func(SyncItem) error) error
	// Query calls fn for the owner's items that meet q (calendar-query).
	Query(ctx context.Context, owner UserID, q SyncQuery, withData bool, fn func(SyncItem) error) error
	// Changes calls fn for every item changed or deleted since token
	// ("" lists them all), and returns the new token (sync-collection). A
	// token it cannot honour is a *SyncError with valid-sync-token.
	Changes(ctx context.Context, owner UserID, token string, withData bool, fn func(SyncChange) error) (string, error)
	// Put creates or replaces one resource of the owner, under its
	// conditions; a refusal is a *SyncError.
	Put(ctx context.Context, owner UserID, p SyncPut) (SyncPutResult, error)
	// Delete removes one resource of the owner, as a deletion in the web
	// app does, under the ETags of If-Match when there are some.
	Delete(ctx context.Context, owner UserID, href string, ifMatch []string) error
	// SetProps keeps the collection's properties a device sets
	// (PROPPATCH).
	SetProps(ctx context.Context, owner UserID, p SyncProps) error
}

// SyncError is a refusal with its precondition: the same fields as
// calobj.Refusal, so that one converts to the other.
type SyncError struct {
	Status  int    // 403, 412, 413, 507
	Code    string // "caldav_uid_conflict", "calendar_too_many"...
	Element string // the precondition, Clark notation: "{urn:ietf:params:xml:ns:caldav}no-uid-conflict"
	Href    string // no-uid-conflict: the other resource's name
}

// Error is the refusal's code and status, never the resource's content.
func (e *SyncError) Error() string {
	return fmt.Sprintf("addon: calendar object refused: %s (%d)", e.Code, e.Status)
}

// The errors of a SyncSource.
var (
	ErrSyncNotFound     = errors.New("addon: no such calendar object")
	ErrSyncTokenInvalid = errors.New("addon: sync token no longer valid")
)
