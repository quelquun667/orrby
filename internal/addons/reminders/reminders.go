// Package reminders is the Reminders addon: things to do, in lists that
// their owner may share with accounts and groups (1.9.0), with an optional date and time, a repeat (every day, week, month
// or year), sorted, grouped, found by their text, and linked to files and
// folders without writing a path into them.
//
// It reaches the core only through addon.Host: its tables are
// a_reminders_*, created by its own goose migrations, and the links live in
// the core (Host.Links), the shares too (Host.Shares). Who may do what on a
// reminder is the level of its list (permit); when a repeating reminder comes back is the pure function NextAfter.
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
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/dataport"
	"github.com/quelquun667/orrby/internal/addonshare"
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
		Version:        "0.3.0",
		// Shares (1.9.0): its objects are shared through the core.
		Capabilities: []string{addon.CapShares},
		Tables: []addon.Table{
			{Name: "a_reminders_reminders"},
			{Name: "a_reminders_fts", Module: "fts5"},
			{Name: "a_reminders_search", Module: "fts5"},
			{Name: "a_reminders_sync"},
			{Name: "a_reminders_gone"},
			{Name: "a_reminders_lists"},
			{Name: "a_reminders_removed"},
			{Name: "a_reminders_views"},
			{Name: "a_reminders_utc_reread_done"},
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

// Start reads again the series written in UTC once (rereadUTC), then
// keeps the Host; Reminders has no background task.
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

// LinkedObjects returns, among objectIDs, the reminders viewer sees: those
// of a list viewer has a level on (None: left out, as for a reminder that
// does not exist). The detail is its due date on the author's wall clock
// (a series written in UTC, tz "UTC", on the clock of its list, #135), or
// "done"; Mine is true for those of viewer's own lists.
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
		SELECT r.id, r.title, coalesce(r.due_local, ''), r.tz, coalesce(r.due_at, 0), l.home_tz,
		       r.done_at IS NOT NULL, r.list_id, l.owner_id, r.repeat <> 'none' OR r.rule_foreign <> ''
		FROM a_reminders_reminders r JOIN a_reminders_lists l ON l.id = r.list_id
		WHERE r.id IN (SELECT value FROM json_each(?))`, idsJSON(objectIDs))
	if err != nil {
		return nil, err
	}
	type found struct {
		id     int64
		title  string
		detail string
		list   string
	}
	var all []found
	owners := map[string]addon.UserID{}
	for rows.Next() {
		var f found
		var due, tz, homeTZ string
		var done, series bool
		var dueAt, listID, owner int64
		if err := rows.Scan(&f.id, &f.title, &due, &tz, &dueAt, &homeTZ, &done, &listID, &owner, &series); err != nil {
			_ = rows.Close()
			return nil, err
		}
		f.detail = strings.Replace(due, "T", " ", 1)
		if home := (list{homeTZ: homeTZ}).home(); series && tz == "UTC" && len(due) == len("2006-01-02T15:04") && dueAt != 0 {
			f.detail = time.UnixMilli(dueAt).In(home).Format("2006-01-02 15:04")
		}
		if done {
			f.detail = "✓"
		}
		f.list = strconv.FormatInt(listID, 10)
		owners[f.list] = addon.UserID(owner)
		all = append(all, f)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil || len(all) == 0 {
		return out, err
	}
	sh, err := h.Shares()
	if err != nil {
		return nil, err
	}
	levels, err := sh.LevelsOf(ctx, viewer, owners)
	if err != nil {
		return nil, err
	}
	for _, f := range all {
		lv := levels[f.list]
		if lv == addonshare.None {
			continue
		}
		out[strconv.FormatInt(f.id, 10)] = addon.LinkedObject{
			Title: f.title, Detail: f.detail, Path: reminderPath(f.id), Mine: lv == addonshare.Owner,
		}
	}
	return out, nil
}

// Search finds the reminders of the lists viewer sees and does not hide
// whose title or note holds every word of query (each word as a prefix),
// best first: the "Reminders" group of the palette.
func (a *Addon) Search(ctx context.Context, viewer addon.UserID, query string, limit int) ([]addon.SearchResult, error) {
	h, err := a.h()
	if err != nil {
		return nil, err
	}
	vs, err := visibleLists(ctx, h, viewer)
	if err != nil {
		return nil, err
	}
	hits, err := searchIn(ctx, h.DB(), scopeOf(shown(vs)), query, limit)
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
