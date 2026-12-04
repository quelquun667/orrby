// Package notes is the Notes addon: Markdown notes private to their author,
// kept in notebooks, tagged, pinned, sorted by date or title, found by their
// text, and linked to files and folders without writing a path into them.
//
// It reaches the core only through addon.Host: its tables are a_notes_*,
// created by its own goose migrations, and the links live in the core
// (Host.Links). Who may do what on a note is the pure function May.
package notes

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// ID is the Notes addon's id: its routes are under /api/v1/addons/notes/
// and its tables are a_notes_*.
const ID = "notes"

// MaxBody is the largest body of a note, in bytes of UTF-8 (1 MiB).
const MaxBody = 1 << 20

//go:embed migrations/*.sql
var migrations embed.FS

// Addon is the Notes addon.
type Addon struct {
	mu   sync.Mutex
	host addon.Host
	// imports holds the accounts whose import runs: one at a time each.
	imports map[addon.UserID]bool
	// indexing: the indexer runs (indexer.go); indexAgain: a kick came
	// while it ran.
	indexing, indexAgain bool
	// indexGen: the generation of the indexer, one per Start.
	indexGen uint64
}

// New returns a Notes addon, not started.
func New() *Addon { return &Addon{} }

var (
	_ addon.Addon      = (*Addon)(nil)
	_ addon.Router     = (*Addon)(nil)
	_ addon.LinkTarget = (*Addon)(nil)
	_ addon.Searcher   = (*Addon)(nil)
)

// Manifest describes the Notes addon. It answers requests, and indexes the
// notes of an import after it (indexer.go): no task and no memory held
// while idle.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_notes_name",
		DescriptionKey: "addon_notes_description",
		Version:        "0.1.0",
		Tables: []addon.Table{
			{Name: "a_notes_notebooks"},
			{Name: "a_notes_tags"},
			{Name: "a_notes_notes"},
			{Name: "a_notes_note_tags"},
			{Name: "a_notes_fts", Module: "fts5"},
			{Name: "a_notes_search", Module: "fts5"},
			{Name: "a_notes_index_queue"},
			{Name: "a_notes_index_gone"},
			{Name: "a_notes_index_defer"},
		},
		Menu: []addon.MenuEntry{
			{ID: "notes", LabelKey: "addon_notes_menu", Path: "/a/notes", Icon: "notebook-pen"},
		},
		Impact: impact,
	}
}

// impact counts the notes, notebooks and tags that erasing would delete;
// the core adds the count of links.
func impact(ctx context.Context, q addon.Querier) ([]addon.Count, error) {
	var notes, notebooks, tags int64
	err := q.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM a_notes_notes),
		(SELECT count(*) FROM a_notes_notebooks),
		(SELECT count(*) FROM a_notes_tags)`).Scan(&notes, &notebooks, &tags)
	if err != nil {
		return nil, err
	}
	return []addon.Count{
		{Key: "addon_notes_impact_notes", N: notes},
		{Key: "addon_notes_impact_notebooks", N: notebooks},
		{Key: "addon_notes_impact_tags", N: tags},
	}, nil
}

// Migrations returns the goose files of the Notes addon.
func (a *Addon) Migrations() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the embed pattern above guarantees the directory
	}
	return sub
}

// Start keeps the Host, and indexes in the background the notes an import
// left queued when Orrby stopped before the end of its indexing.
func (a *Addon) Start(_ context.Context, h addon.Host) error {
	a.mu.Lock()
	a.host = h
	a.mu.Unlock()
	a.newIndexGen()
	a.kickIndexer()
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

// notePath is the web app page of a note.
func notePath(id int64) string { return "/a/notes/" + strconv.FormatInt(id, 10) }

// idsJSON turns object ids into a JSON array of the note ids among them, so
// that a query takes any number of ids in one parameter (json_each): one
// query whatever the number of links of others, and no limit of SQLite
// parameters.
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

// LinkedObjects returns, among objectIDs, the notes viewer owns: a note is
// private to its author (May), which the query applies with its owner
// filter. It runs one query whatever the number of ids.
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
		SELECT n.id, n.title, substr(n.body, 1, 400), coalesce(b.name, '')
		FROM a_notes_notes n LEFT JOIN a_notes_notebooks b ON b.id = n.notebook_id
		WHERE n.owner_id = ? AND n.id IN (SELECT value FROM json_each(?))`,
		int64(viewer), idsJSON(objectIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var title, start, notebook string
		if err := rows.Scan(&id, &title, &start, &notebook); err != nil {
			return nil, err
		}
		out[strconv.FormatInt(id, 10)] = addon.LinkedObject{
			Title: displayTitle(title, start), Detail: notebook, Path: notePath(id), Mine: true,
		}
	}
	return out, rows.Err()
}

// Search finds viewer's notes whose title or text holds every word of
// query (each word as a prefix), best first: the "Notes" group of the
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
	for i, hit := range hits {
		out[i] = addon.SearchResult{ObjectID: strconv.FormatInt(hit.id, 10), Title: hit.title,
			Snippet: hit.snippet, Path: notePath(hit.id)}
	}
	return out, nil
}

// maxQueryWords bounds the words of a search: more are ignored.
const maxQueryWords = 16

// matchQuery turns what a person typed into an FTS5 query that cannot be a
// syntax error: it keeps the words (letters, digits and combining marks,
// as the unicode61 tokenizer sees them), quotes each as a prefix, and
// joins them with AND. Quotes, *, -, ^, :, parentheses and the operators
// AND, OR, NOT and NEAR are searched as text or dropped, never obeyed.
// It returns "" when nothing is left to search.
func matchQuery(q string) string {
	words := strings.FieldsFunc(q, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.Is(unicode.M, r)
	})
	if len(words) > maxQueryWords {
		words = words[:maxQueryWords]
	}
	parts := make([]string, 0, len(words))
	for _, w := range words {
		// A word is only letters, digits and marks: it holds no quote.
		parts = append(parts, `"`+w+`"*`)
	}
	return strings.Join(parts, " AND ")
}

// ownerMatch restricts an FTS5 query to the notes of one account and to the
// title and the body: the owner is a word of the index (the column
// owner_id), so the ranking never meets the notes of the others, and the
// words a person types are never looked for in that column.
func ownerMatch(owner addon.UserID, match string) string {
	return `{owner_id} : "` + strconv.FormatInt(int64(owner), 10) + `" AND {title body} : (` + match + `)`
}

// hit is one note found by search.
type hit struct {
	id       int64
	title    string
	snippet  string
	notebook sql.NullInt64
	updated  int64
}

// search runs the text search for viewer, at most limit notes. A note
// queued for the indexer is left out: the index may still hold the values
// it had before an import changed it.
func search(ctx context.Context, db *sql.DB, viewer addon.UserID, query string, limit int) ([]hit, error) {
	match := matchQuery(query)
	if match == "" || limit <= 0 {
		return []hit{}, nil
	}
	rows, err := db.QueryContext(ctx, `
		SELECT n.id, n.title, substr(n.body, 1, 400), n.notebook_id, n.updated_at,
		       snippet(a_notes_search, 1, '', '', '…', 16)
		FROM a_notes_search JOIN a_notes_notes n ON n.id = a_notes_search.rowid
		WHERE a_notes_search MATCH ? AND n.owner_id = ?
		  AND NOT EXISTS (SELECT 1 FROM a_notes_index_queue q WHERE q.note_id = n.id)
		ORDER BY bm25(a_notes_search, 10.0, 1.0, 0.0), n.id LIMIT ?`,
		ownerMatch(viewer, match), int64(viewer), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []hit{}
	for rows.Next() {
		var x hit
		var start string
		if err := rows.Scan(&x.id, &x.title, &start, &x.notebook, &x.updated, &x.snippet); err != nil {
			return nil, err
		}
		x.title = displayTitle(x.title, start)
		x.snippet = oneLine(x.snippet, 200)
		out = append(out, x)
	}
	return out, rows.Err()
}

// displayTitle is the title shown for a note: its title, or the first line
// of its text when it has none.
func displayTitle(title, bodyStart string) string {
	if strings.TrimSpace(title) != "" {
		return title
	}
	for line := range strings.SplitSeq(bodyStart, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#>*-+ "))
		if line != "" {
			return oneLine(line, 80)
		}
	}
	return ""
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
