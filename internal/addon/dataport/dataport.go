// Package dataport holds what the export and import routes of the addons
// (Calendar, Reminders) share: the answer of an import, the lock that lets
// one import run at a time for a person, and the body written to the
// core's spool file, never held in memory.
package dataport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// MaxListed bounds the entries of Skipped and Simplified together; More
// counts the rest.
const MaxListed = 100

// maxName is the length of a name in the lists, in characters.
const maxName = 100

// The reasons of a skipped element.
const (
	TooLarge = "too_large"
	Invalid  = "invalid"
	Empty    = "empty"
	// Duplicate is a second element of an identifier in the same file:
	// the first one is kept.
	Duplicate = "duplicate"
	// OutOfRange is an element with a date before 1900 or after 2999,
	// which the Calendar and the Reminders do not take (#68).
	OutOfRange = "out_of_range"
)

// The details an import may lose.
const (
	LostAlarm      = "alarm"
	LostAttendees  = "attendees"
	LostRepeat     = "repeat"
	LostTimezone   = "timezone"
	LostAttachment = "attachment"
	LostPriority   = "priority"
	LostSubtasks   = "subtasks"
	// LostList is a reminder's list (CATEGORIES), which Orrby does not keep.
	LostList = "list"
)

// Skipped is an element not imported.
type Skipped struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// Simplified is an element imported without some of its details.
type Simplified struct {
	Name string   `json:"name"`
	Lost []string `json:"lost"`
}

// Result is the answer of an import.
type Result struct {
	Added      int          `json:"added"`
	Updated    int          `json:"updated"`
	Unchanged  int          `json:"unchanged"`
	Skipped    []Skipped    `json:"skipped"`
	Simplified []Simplified `json:"simplified"`
	More       int          `json:"more"`
}

// NewResult is an empty answer, its lists empty rather than null.
func NewResult() *Result { return &Result{Skipped: []Skipped{}, Simplified: []Simplified{}} }

// Name is a title as the lists show it: at most 100 characters.
func Name(title string) string {
	if !utf8.ValidString(title) {
		title = string([]rune(title)) // invalid bytes become U+FFFD
	}
	if utf8.RuneCountInString(title) <= maxName {
		return title
	}
	return string([]rune(title)[:maxName])
}

func (r *Result) full() bool { return len(r.Skipped)+len(r.Simplified) >= MaxListed }

// Skip lists an element not imported.
func (r *Result) Skip(name, reason string) {
	if r.full() {
		r.More++
		return
	}
	r.Skipped = append(r.Skipped, Skipped{Name: Name(name), Reason: reason})
}

// Simplify lists an element imported without lost; nothing when lost is
// empty.
func (r *Result) Simplify(name string, lost []string) {
	if len(lost) == 0 {
		return
	}
	if r.full() {
		r.More++
		return
	}
	r.Simplified = append(r.Simplified, Simplified{Name: Name(name), Lost: lost})
}

// Running lets one import run at a time for each person.
type Running struct {
	mu  sync.Mutex
	ids map[addon.UserID]bool
}

// Begin marks an import of id as running and returns the function that
// ends it; ok is false when one already runs.
func (g *Running) Begin(id addon.UserID) (end func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ids[id] {
		return nil, false
	}
	if g.ids == nil {
		g.ids = map[addon.UserID]bool{}
	}
	g.ids[id] = true
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		delete(g.ids, id)
	}, true
}

// The units of a ceiling an import may go over (the unit of a 422).
const (
	UnitEvents    = "events"
	UnitReminders = "reminders"
	UnitBytes     = "bytes"
)

// OverLimit is an import that would take the person over a ceiling of
// their account: Unit names it (UnitEvents, UnitReminders, UnitBytes),
// Existing is what they have before the import, Adding what the import
// adds, Limit the ceiling.
type OverLimit struct {
	Unit     string
	Existing int64
	Adding   int64
	Limit    int64
}

func (e *OverLimit) Error() string { return "dataport: over the " + e.Unit + " ceiling" }

// errorBody is the error answer of the addons; a 422 carries the figures
// of the ceiling next to the code and the message.
type errorBody struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Unit     string `json:"unit,omitempty"`
	Existing *int64 `json:"existing,omitempty"`
	Adding   *int64 `json:"adding,omitempty"`
	Limit    *int64 `json:"limit,omitempty"`
}

// WriteError answers status with the error code and message, as the
// addons do.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, struct {
		Error errorBody `json:"error"`
	}{errorBody{Code: code, Message: message}})
}

// WriteOverLimit answers 422 import_over_limit with the figures of e, flat
// in the error object.
func WriteOverLimit(w http.ResponseWriter, e *OverLimit) {
	writeJSON(w, http.StatusUnprocessableEntity, struct {
		Error errorBody `json:"error"`
	}{errorBody{Code: "import_over_limit", Message: "the import would go over a limit of your account",
		Unit: e.Unit, Existing: &e.Existing, Adding: &e.Adding, Limit: &e.Limit}})
}

// WriteResult answers 200 with r.
func WriteResult(w http.ResponseWriter, r *Result) { writeJSON(w, http.StatusOK, r) }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Zone is the zone the ?tz= parameter of an import names (the browser's),
// for the times without a zone of a file without X-WR-TIMEZONE; UTC when
// it is missing or names no zone.
func Zone(r *http.Request) *time.Location {
	if loc, ok := recur.LoadZone(r.URL.Query().Get("tz")); ok {
		return loc
	}
	return time.UTC
}

// Spool writes the body of r, at most limit bytes, to a spool file of the
// core and returns it at its start; the caller closes it, which removes it.
// It has answered when it returns nil: 413 import_too_large, 500, or what
// fail answers for the error of Host.Spool (the addon's own mapping: 507
// <addon>_disk_full for addon.ErrDiskFull, 503 once the addon is stopped).
func Spool(w http.ResponseWriter, r *http.Request, h addon.Host, limit int64,
	fail func(http.ResponseWriter, addon.Host, error)) *os.File {
	f, err := h.Spool()
	if err != nil {
		fail(w, h, fmt.Errorf("import: no spool file: %w", err))
		return nil
	}
	_, err = io.Copy(f, http.MaxBytesReader(w, r.Body, limit))
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err == nil {
		return f
	}
	_ = f.Close()
	if mbe := (*http.MaxBytesError)(nil); errors.As(err, &mbe) {
		WriteError(w, http.StatusRequestEntityTooLarge, "import_too_large", "the file is too large")
		return nil
	}
	h.Logger().Error("import: spool the body", "err", err)
	WriteError(w, http.StatusInternalServerError, "internal", "internal error")
	return nil
}
