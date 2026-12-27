// Package calendar is the Calendar addon: several calendars per account,
// each shared through the core with accounts and groups, to read or to
// change (1.9.0), holding events at a time or over whole days, that may repeat every day, week, month or
// year at the same time on the wall clock, with one occurrence changed or
// deleted on its own, found by their text, and linked to files and folders
// without writing a path into them. It is a sync source (addon.SyncSource)
// that the caldav addon serves to phones and computers: an event a device
// wrote keeps its text byte for byte, its columns drawn from it (sync.go,
// resource.go).
//
// It reaches the core only through addon.Host: its tables are
// a_calendar_*, created by its own goose migrations, and the links live in
// the core (Host.Links). Who may do what on a calendar and its events is
// the pure function addonshare.Decide, through Host.Shares (calendars.go);
// the occurrences of a series in a window are the pure method
// series.expand, on the rules of internal/addon/recur that Reminders uses.
package calendar

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/dataport"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// ID is the Calendar addon's id: its routes are under
// /api/v1/addons/calendar/ and its tables are a_calendar_*.
const ID = "calendar"

//go:embed migrations/*.sql
var migrations embed.FS

// Addon is the Calendar addon.
type Addon struct {
	mu   sync.Mutex
	host addon.Host
	// imports lets one import run at a time for each person.
	imports dataport.Running
}

// New returns a Calendar addon, not started.
func New() *Addon { return &Addon{} }

var (
	_ addon.Addon      = (*Addon)(nil)
	_ addon.Router     = (*Addon)(nil)
	_ addon.LinkTarget = (*Addon)(nil)
	_ addon.Searcher   = (*Addon)(nil)
	_ addon.SyncSource = (*Addon)(nil)
)

// Manifest describes the Calendar addon. It answers requests only: no task
// and no memory held while idle.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_calendar_name",
		DescriptionKey: "addon_calendar_description",
		Version:        "0.3.0",
		// Shares (1.9.0): its objects are shared through the core.
		Capabilities: []string{addon.CapShares},
		Tables: []addon.Table{
			{Name: "a_calendar_events"},
			{Name: "a_calendar_exceptions"},
			{Name: "a_calendar_search", Module: "fts5"},
			{Name: "a_calendar_sync"},
			{Name: "a_calendar_gone"},
			{Name: "a_calendar_calendars"},
			{Name: "a_calendar_removed"},
			{Name: "a_calendar_views"},
			// 1.14.0: one row once the series written in UTC are read
			// again (#135).
			{Name: "a_calendar_utc_reread_done"},
		},
		Menu: []addon.MenuEntry{
			{ID: "calendar", LabelKey: "addon_calendar_menu", Path: "/a/calendar", Icon: "calendar-days"},
		},
		Impact: impact,
	}
}

// impact counts the events that erasing would delete; the core adds the
// count of links.
func impact(ctx context.Context, q addon.Querier) ([]addon.Count, error) {
	var n int64
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_calendar_events`).Scan(&n); err != nil {
		return nil, err
	}
	return []addon.Count{{Key: "addon_calendar_impact_events", N: n}}, nil
}

// Migrations returns the goose files of the Calendar addon.
func (a *Addon) Migrations() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the embed pattern above guarantees the directory
	}
	return sub
}

// Start reads again the series written in UTC once (rereadUTC), then
// keeps the Host; Calendar has no background task.
func (a *Addon) Start(ctx context.Context, h addon.Host) error {
	if err := rereadUTC(ctx, h); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host = h
	return nil
}

// Stop forgets the Host.
func (a *Addon) Stop(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host = nil
	return nil
}

func (a *Addon) h() (addon.Host, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.host == nil {
		return nil, addon.ErrStopped
	}
	return a.host, nil
}

// eventPath is the web app page of an event.
func eventPath(id int64) string { return "/a/calendar/" + strconv.FormatInt(id, 10) }

// objectIDsJSON turns object ids into a JSON array of the event ids among
// them, so that a query takes any number of ids in one parameter.
func objectIDsJSON(objectIDs []string) string {
	ids := make([]int64, 0, len(objectIDs))
	for _, s := range objectIDs {
		if id, err := strconv.ParseInt(s, 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	return idsJSON(ids)
}

// idsJSON is a JSON array of ids.
func idsJSON(ids []int64) string {
	if ids == nil {
		ids = []int64{}
	}
	b, _ := json.Marshal(ids) // a slice of int64 always marshals
	return string(b)
}

// when is the start of an event as a line: "2026-11-20 09:00", or the day
// alone for an event over whole days. A series written in UTC, whose
// columns are on UTC's clock (#135), is shown on its calendar's, as the
// web shows it; an event alone whose zone is UTC keeps its author's wall
// clock, as in 1.13.
func (e event) when() string {
	if e.allDay {
		return e.start.Date()
	}
	c := e.start
	if e.kept && e.tz == "UTC" {
		if e.repeat != recur.Once || e.foreign != "" {
			c = wallOf(recur.Instant(c, time.UTC).In(e.readZone()))
		}
	}
	return c.Date() + " " + c.Clock()
}

// LinkedObjects returns, among objectIDs, the events of the calendars
// viewer sees (Read is enough): the details panel of a file shared with
// others lists nothing of a calendar the viewer does not see. The detail is
// the start on the author's wall clock.
func (a *Addon) LinkedObjects(ctx context.Context, viewer addon.UserID, objectIDs []string) (map[string]addon.LinkedObject, error) {
	h, err := a.h()
	if err != nil {
		return nil, err
	}
	out := map[string]addon.LinkedObject{}
	if len(objectIDs) == 0 {
		return out, nil
	}
	seen, err := a.visible(ctx, h, viewer)
	if err != nil {
		return nil, err
	}
	list, err := linkedEvents(ctx, h.DB(), calIDs(seen), objectIDsJSON(objectIDs), len(objectIDs))
	if err != nil {
		return nil, err
	}
	for _, e := range list {
		out[strconv.FormatInt(e.id, 10)] = addon.LinkedObject{
			Title: e.title, Detail: e.when(), Path: eventPath(e.id), Mine: e.owner == viewer,
		}
	}
	return out, nil
}

// Search finds the events of the calendars viewer shows (hidden ones left
// out) whose title, place or description holds every word of query (each
// word as a prefix), best first: the "Calendar" group of the palette.
func (a *Addon) Search(ctx context.Context, viewer addon.UserID, query string, limit int) ([]addon.SearchResult, error) {
	h, err := a.h()
	if err != nil {
		return nil, err
	}
	hits, _, err := a.searchShown(ctx, h, viewer, query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]addon.SearchResult, len(hits))
	for i, x := range hits {
		snippet := x.snippet
		if snippet == "" {
			snippet = x.e.when()
		}
		out[i] = addon.SearchResult{ObjectID: strconv.FormatInt(x.e.id, 10), Title: x.e.title,
			Snippet: snippet, Path: eventPath(x.e.id)}
	}
	return out, nil
}

// maxQueryWords bounds the words of a search: more are ignored.
const maxQueryWords = 16

// matchQuery turns what a person typed into an FTS5 query that cannot be a
// syntax error: it keeps the words (letters, digits and combining marks),
// quotes each as a prefix, and joins them with AND. It returns "" when
// nothing is left to search.
func matchQuery(q string) string {
	words := strings.FieldsFunc(q, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.Is(unicode.M, r)
	})
	if len(words) > maxQueryWords {
		words = words[:maxQueryWords]
	}
	parts := make([]string, 0, len(words))
	for _, w := range words {
		parts = append(parts, `"`+w+`"*`)
	}
	return strings.Join(parts, " AND ")
}

// oneLine collapses white space and cuts s to at most n characters, on a
// character boundary.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n])) + "…"
}
