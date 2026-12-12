// Package calobj holds the calendar object resources of CalDAV (#68): one
// event or task with the occurrences changed of it and its time zones, as a
// device wrote it. It reads one (Parse) and says why it refuses one
// (Refusal, with the precondition of RFC 4791), writes it back byte for
// byte (Encode), cuts an import file into them (Split), and holds the pure
// decisions of the synchronisation: names, ETags, sync tokens, If-Match,
// the purge of the traces of deletions, and the time-range filter.
//
// It imports only ical, recur and the standard library: the Calendar and
// Reminders addons and the caldav addon share it.
package calobj

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon/ical"
)

// The limits of a calendar object resource and of the traces.
const (
	MaxResource  = 1 << 20 // bytes of one resource
	MaxOverrides = 1000    // occurrences changed: calendar.MaxExceptionsPerEvent
	MaxZones     = 20      // VTIMEZONEs of one resource
	GoneKeep     = 90 * 24 * time.Hour
	GoneMax      = 10000 // traces kept per collection
)

// The namespaces of the preconditions, in Clark notation.
const (
	nsCalDAV = "{urn:ietf:params:xml:ns:caldav}"
)

// Refusal is a resource refused, with what to answer: the fields of
// addon.SyncError, in its order, so that one converts to the other.
type Refusal struct {
	Status  int    // 403, 413
	Code    string // "caldav_invalid_object"...
	Element string // the precondition, Clark notation
	Href    string // no-uid-conflict: the other resource's name
	// Privilege: a need-privileges refusal's privilege (as addon.SyncError,
	// which converts to and from Refusal).
	Privilege string
}

func (r *Refusal) Error() string { return "calobj: " + r.Code }

// The refusals of Parse.
var (
	errInvalidData = func() *Refusal {
		return &Refusal{Status: 403, Code: "caldav_invalid_data", Element: nsCalDAV + "valid-calendar-data"}
	}
	errInvalidObject = func() *Refusal {
		return &Refusal{Status: 403, Code: "caldav_invalid_object", Element: nsCalDAV + "valid-calendar-object-resource"}
	}
	errWrongComponent = func() *Refusal {
		return &Refusal{Status: 403, Code: "caldav_wrong_component", Element: nsCalDAV + "supported-calendar-component"}
	}
	errTooLarge = func() *Refusal {
		return &Refusal{Status: 413, Code: "caldav_resource_too_large", Element: nsCalDAV + "max-resource-size"}
	}
)

// Resource is one calendar object resource, kept whole.
type Resource struct {
	Cal       *ical.Component   // the VCALENDAR, all its children in their order
	UID       string            // the UID, its TEXT value
	Master    *ical.Component   // the component without RECURRENCE-ID
	Overrides []*ical.Component // with RECURRENCE-ID, in the order of the text
	// Duplicates are, in a file Split cuts, the main components of the
	// same UID after the first: left out of Cal, for the caller to skip
	// (dataport.Duplicate). Never set by Parse.
	Duplicates []*ical.Component
}

// mainComponents are the components a calendar collection holds one type
// of (RFC 4791 supported-calendar-component-set).
var mainComponents = []string{"VEVENT", "VTODO", "VJOURNAL", "VFREEBUSY", "VAVAILABILITY"}

// componentOf is the component a collection holds: kind is the collection,
// "events" (VEVENT) or "reminders" (VTODO), or the component's name.
func componentOf(kind string) (string, bool) {
	switch strings.ToUpper(kind) {
	case "EVENTS", "VEVENT":
		return "VEVENT", true
	case "REMINDERS", "VTODO":
		return "VTODO", true
	}
	return "", false
}

// Parse reads one calendar object resource for the collection kind
// ("events" or "reminders"), as a PUT gives it. A refusal is a *Refusal:
//   - over MaxResource bytes: 413 caldav_resource_too_large;
//   - not UTF-8 once unfolded, or not iCalendar: 403 caldav_invalid_data;
//   - not exactly one VCALENDAR, METHOD (RFC 4791), no UID, several UIDs, a
//     UID over 255 bytes, no main component (only occurrences changed: an
//     invitation to one date), two of them, two components for one
//     RECURRENCE-ID, more than MaxOverrides changed or MaxZones VTIMEZONEs:
//     403 caldav_invalid_object;
//   - a VEVENT, VTODO, VJOURNAL, VFREEBUSY or VAVAILABILITY not of the
//     collection: 403 caldav_wrong_component. An X- component is kept.
//
// The dates are not looked at: the addon refuses those out of 1900 to 2999.
// A cancelled ctx is returned as is.
func Parse(ctx context.Context, body []byte, kind string) (*Resource, error) {
	want, ok := componentOf(kind)
	if !ok {
		return nil, fmt.Errorf("calobj: unknown collection %q", kind)
	}
	if len(body) > MaxResource {
		return nil, errTooLarge()
	}
	if !utf8.Valid(unfold(body)) {
		return nil, errInvalidData()
	}
	cal, err := ical.Parse(ctx, bytes.NewReader(body))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if n, begins := calendars(body); n > 1 || begins > ical.MaxChildren {
			return nil, errInvalidObject()
		}
		return nil, errInvalidData()
	}
	if cal.Has("METHOD") {
		return nil, errInvalidObject()
	}
	res := &Resource{Cal: cal}
	zones := 0
	recurrences := map[string]bool{}
	for _, c := range cal.Children {
		if c.Name == "VTIMEZONE" {
			if zones++; zones > MaxZones {
				return nil, errInvalidObject()
			}
			continue
		}
		if !isMain(c.Name) {
			continue
		}
		if c.Name != want {
			return nil, errWrongComponent()
		}
		uids := c.All("UID")
		if len(uids) != 1 {
			return nil, errInvalidObject()
		}
		uid := uids[0].Text()
		switch {
		case uid == "" || len(uid) > 255:
			return nil, errInvalidObject()
		case res.UID == "":
			res.UID = uid
		case uid != res.UID:
			return nil, errInvalidObject()
		}
		rid, ok := c.Get("RECURRENCE-ID")
		if !ok {
			if res.Master != nil {
				return nil, errInvalidObject()
			}
			res.Master = c
			continue
		}
		key := rid.Param("TZID") + "|" + strings.ToUpper(strings.TrimSpace(rid.Value))
		if recurrences[key] || len(res.Overrides) >= MaxOverrides {
			return nil, errInvalidObject()
		}
		recurrences[key] = true
		res.Overrides = append(res.Overrides, c)
	}
	if res.Master == nil {
		return nil, errInvalidObject()
	}
	return res, nil
}

func isMain(name string) bool {
	for _, m := range mainComponents {
		if name == m {
			return true
		}
	}
	return false
}

// unfold is body without its folds: a fold may cut a UTF-8 character in two
// (RFC 5545, 3.1), the line it makes must not.
func unfold(body []byte) []byte {
	if !bytes.Contains(body, []byte("\n ")) && !bytes.Contains(body, []byte("\n\t")) {
		return body
	}
	out := make([]byte, 0, len(body))
	for i := 0; i < len(body); i++ {
		if body[i] == '\n' && i+1 < len(body) && (body[i+1] == ' ' || body[i+1] == '\t') {
			out = bytes.TrimSuffix(out, []byte("\r"))
			i++
			continue
		}
		out = append(out, body[i])
	}
	return out
}

// calendars counts the lines BEGIN:VCALENDAR of body, and all the BEGIN
// lines.
func calendars(body []byte) (n, begins int) {
	for _, line := range bytes.Split(body, []byte("\n")) {
		l := strings.ToUpper(strings.TrimSpace(string(bytes.TrimPrefix(line, []byte("\xEF\xBB\xBF")))))
		if strings.HasPrefix(l, "BEGIN:") {
			begins++
		}
		if l == "BEGIN:VCALENDAR" {
			n++
		}
	}
	return n, begins
}

// Encode writes the resource: what Parse read and nothing changed comes out
// byte for byte; a line changed (its Raw cleared) is written folded.
func (r *Resource) Encode() []byte {
	var b bytes.Buffer
	if err := ical.Encode(&b, r.Cal); err != nil {
		return nil // a bytes.Buffer does not fail
	}
	return b.Bytes()
}

// maxSplit bounds the components an import file holds: Split keeps them
// all until the end of the file, the occurrences changed of an event may
// come anywhere.
const maxSplit = 200000

// errSplitTooMany: an import file with more than maxSplit components.
var errSplitTooMany = errors.New("calobj: too many components in the file")

// Split cuts an import file into resources of the collection kind, one per
// UID, in the order of the file: the main component and its occurrences
// changed wherever they are, a copy of the VTIMEZONEs they name, and the
// calendar's own properties but METHOD (an export of Google holds
// METHOD:PUBLISH). The lines are kept as read. Components of another type
// are left out. A second main component of a UID is not kept: it comes in
// Duplicates of the first one's resource, which keeps the first.
//
// Split does not judge the resources: the caller passes each through the
// path of a PUT (Parse of its Encode), which refuses those a PUT would. A
// component over the reader's limits comes alone, TooLarge set on Master:
// the caller skips it (too_large). The caller bounds the size of r. An
// error of fn stops the reading and is returned as is.
func Split(ctx context.Context, r io.Reader, kind string, fn func(*Resource) error) error {
	want, ok := componentOf(kind)
	if !ok {
		return fmt.Errorf("calobj: unknown collection %q", kind)
	}
	type group struct {
		uid   string
		comps []*ical.Component
	}
	var groups []*group
	byUID := map[string]*group{}
	zones := map[string]*ical.Component{}
	count := 0
	cal, err := ical.Decode(r, func(_, c *ical.Component) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if count++; count > maxSplit {
			return errSplitTooMany
		}
		switch c.Name {
		case "VTIMEZONE":
			if id := c.Text("TZID"); id != "" && zones[id] == nil && len(zones) < ical.MaxZones {
				zones[id] = c
			}
		case want:
			uid := c.Text("UID")
			if uid == "" || c.TooLarge {
				groups = append(groups, &group{comps: []*ical.Component{c}})
				return nil
			}
			g := byUID[uid]
			if g == nil {
				g = &group{uid: uid}
				byUID[uid] = g
				groups = append(groups, g)
			}
			g.comps = append(g.comps, c)
		}
		return nil
	})
	if err != nil {
		return err
	}
	var head []ical.Prop
	for _, p := range cal.Props {
		switch p.Name {
		case "METHOD":
			continue
		case "VERSION", "PRODID", "CALSCALE":
			if hasProp(head, p.Name) {
				continue
			}
		}
		head = append(head, p)
	}
	for _, g := range groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		res := &Resource{UID: g.uid, Cal: &ical.Component{Name: "VCALENDAR", Props: head}}
		var kept []*ical.Component
		for _, c := range g.comps {
			switch {
			case c.Has("RECURRENCE-ID"):
				res.Overrides = append(res.Overrides, c)
			case res.Master == nil:
				res.Master = c
			default:
				res.Duplicates = append(res.Duplicates, c)
				continue
			}
			kept = append(kept, c)
		}
		for _, id := range tzids(kept) {
			if z := zones[id]; z != nil {
				res.Cal.Children = append(res.Cal.Children, clone(z))
			}
		}
		res.Cal.Children = append(res.Cal.Children, kept...)
		if err := fn(res); err != nil {
			return err
		}
	}
	return nil
}

func hasProp(props []ical.Prop, name string) bool {
	for _, p := range props {
		if p.Name == name {
			return true
		}
	}
	return false
}

// tzids are the TZIDs the components name, theirs included, in the order
// met.
func tzids(comps []*ical.Component) []string {
	var out []string
	var walk func(c *ical.Component)
	walk = func(c *ical.Component) {
		for _, p := range c.Props {
			if id := p.Param("TZID"); id != "" && !contains(out, id) {
				out = append(out, id)
			}
		}
		for _, k := range c.Children {
			walk(k)
		}
	}
	for _, c := range comps {
		walk(c)
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// clone copies a component and its children; the parameters are shared.
func clone(c *ical.Component) *ical.Component {
	cp := *c
	cp.Props = append([]ical.Prop(nil), c.Props...)
	cp.Children = make([]*ical.Component, len(c.Children))
	for i, k := range c.Children {
		cp.Children[i] = clone(k)
	}
	return &cp
}

// Shape is what Orrby could not keep in its columns, shown rather than
// lost (the JSON of the column shape; the empty fields omitted):
// untitled (no SUMMARY), truncated (title, place, description cut),
// kept (alarms, attendees, attachments, priority, subtasks, other: kept
// for the devices, not shown), zone ("guessed" by MatchZone, "unknown":
// read in the collection's zone), floating (a time without zone),
// dueFrom ("DTSTART": a task's due date read from its start).
type Shape struct {
	Untitled  bool     `json:"untitled,omitempty"`
	Truncated []string `json:"truncated,omitempty"`
	Kept      []string `json:"kept,omitempty"`
	Zone      string   `json:"zone,omitempty"`
	Floating  bool     `json:"floating,omitempty"`
	DueFrom   string   `json:"dueFrom,omitempty"`
}

// ValidHref reports a name a client may give a resource: one path segment,
// decoded, of 1 to 255 bytes of valid UTF-8, without "/", "\" or a control
// character, and neither "." nor "..". It need not end with ".ics".
func ValidHref(name string) bool {
	if name == "" || len(name) > 255 || name == "." || name == ".." || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// DefaultHref is the name of a resource no client named: "<uid>.ics" when
// the UID is safe in an address (at most 200 bytes of letters, digits and
// "@._~-"), "orrby-<id>.ics" otherwise. The migration fills the names the
// same way.
func DefaultHref(uid string, id int64) string {
	safe := uid != "" && len(uid) <= 200
	for i := 0; safe && i < len(uid); i++ {
		c := uid[i]
		safe = c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("@._~-", c) >= 0
	}
	if safe {
		return uid + ".ics"
	}
	return fmt.Sprintf("orrby-%d.ics", id)
}
