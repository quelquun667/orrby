// Package reminders is the Reminders addon: things to do, private to their
// author, with an optional date and time, a repeat (every day, week, month
// or year), sorted, grouped, found by their text, and linked to files and
// folders without writing a path into them.
//
// It reaches the core only through addon.Host: its tables are
// a_reminders_*, created by its own goose migrations, and the links live in
// the core (Host.Links). Who may do what on a reminder is the pure function
// May; when a repeating reminder comes back is the pure function NextAfter.
// It shows nothing outside the browser in this version: due reminders are
// counted on the sidebar entry and listed under "Today".
package reminders

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/dataport"
)

// ID is the Reminders addon's id: its routes are under
// /api/v1/addons/reminders/ and its tables are a_reminders_*.
const ID = "reminders"

//go:embed migrations/*.sql
var migrations embed.FS

// Addon is the Reminders addon.
type Addon struct {
	mu   sync.Mutex
	host addon.Host
	// imports lets one import run at a time for each person.
	imports dataport.Running
}

// New returns a Reminders addon, not started.
func New() *Addon { return &Addon{} }

var (
	_ addon.Addon      = (*Addon)(nil)
	_ addon.Router     = (*Addon)(nil)
	_ addon.LinkTarget = (*Addon)(nil)
	_ addon.Searcher   = (*Addon)(nil)
	_ addon.SyncSource = (*Addon)(nil)
)

// Manifest describes the Reminders addon. It answers requests only: no
// task and no memory held while idle.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_reminders_name",
		DescriptionKey: "addon_reminders_description",
		Version:        "0.2.0",
		// Shares (1.9.0): its objects are shared through the core.
		Capabilities: []string{addon.CapShares},
		Tables: []addon.Table{
			{Name: "a_reminders_reminders"},
			{Name: "a_reminders_fts", Module: "fts5"},
			{Name: "a_reminders_search", Module: "fts5"},
			{Name: "a_reminders_sync"},
			{Name: "a_reminders_gone"},
		},
		Menu: []addon.MenuEntry{
			{ID: "reminders", LabelKey: "addon_reminders_menu", Path: "/a/reminders", Icon: "bell"},
		},
		Impact: impact,
	}
}

// impact counts the reminders that erasing would delete; the core adds the
// count of links.
func impact(ctx context.Context, q addon.Querier) ([]addon.Count, error) {
	var n int64
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_reminders_reminders`).Scan(&n); err != nil {
		return nil, err
	}
	return []addon.Count{{Key: "addon_reminders_impact_reminders", N: n}}, nil
}

// Migrations returns the goose files of the Reminders addon.
func (a *Addon) Migrations() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the embed pattern above guarantees the directory
	}
	return sub
}

// Start keeps the Host; Reminders has no background task.
func (a *Addon) Start(_ context.Context, h addon.Host) error {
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

// reminderPath is the web app page of a reminder.
func reminderPath(id int64) string { return "/a/reminders/" + strconv.FormatInt(id, 10) }

// idsJSON turns object ids into a JSON array of the reminder ids among
// them, so that a query takes any number of ids in one parameter.
func idsJSON(objectIDs []string) string {
	ids := make([]int64, 0, len(objectIDs))
	for _, s := range objectIDs {
		if id, err := strconv.ParseInt(s, 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	b, _ := json.Marshal(ids) // a slice of int64 always marshals
	return string(b)
}

// LinkedObjects returns, among objectIDs, the reminders viewer owns: a
// reminder is private to its author (May), which the query applies with its
// owner filter. The detail is its due date on the author's wall clock, or
// "done".
func (a *Addon) LinkedObjects(ctx context.Context, viewer addon.UserID, objectIDs []string) (map[string]addon.LinkedObject, error) {
	h, err := a.h()
	if err != nil {
		return nil, err
	}
	out := map[string]addon.LinkedObject{}
	if len(objectIDs) == 0 {
		return out, nil
	}
	rows, err := h.DB().QueryContext(ctx, `
		SELECT id, title, coalesce(due_local, ''), done_at IS NOT NULL
		FROM a_reminders_reminders
		WHERE owner_id = ? AND id IN (SELECT value FROM json_each(?))`,
		int64(viewer), idsJSON(objectIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var title, due string
		var done bool
		if err := rows.Scan(&id, &title, &due, &done); err != nil {
			return nil, err
		}
		detail := strings.Replace(due, "T", " ", 1)
		if done {
			detail = "✓"
		}
		out[strconv.FormatInt(id, 10)] = addon.LinkedObject{
			Title: title, Detail: detail, Path: reminderPath(id), Mine: true,
		}
	}
	return out, rows.Err()
}

// Search finds viewer's reminders whose title or note holds every word of
// query (each word as a prefix), best first: the "Reminders" group of the
// palette.
func (a *Addon) Search(ctx context.Context, viewer addon.UserID, query string, limit int) ([]addon.SearchResult, error) {
	h, err := a.h()
	if err != nil {
		return nil, err
	}
	hits, err := search(ctx, h.DB(), viewer, query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]addon.SearchResult, len(hits))
	for i, x := range hits {
		out[i] = addon.SearchResult{ObjectID: strconv.FormatInt(x.r.id, 10), Title: x.r.title,
			Snippet: x.snippet, Path: reminderPath(x.r.id)}
	}
	return out, nil
}

// maxQueryWords bounds the words of a search: more are ignored.
const maxQueryWords = 16

// matchQuery turns what a person typed into an FTS5 query that cannot be a
// syntax error: it keeps the words (letters, digits and combining marks),
// quotes each as a prefix, and joins them with AND. Quotes, *, -, ^, :,
// parentheses and the operators AND, OR, NOT and NEAR are searched as text
// or dropped, never obeyed. It returns "" when nothing is left to search.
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
