//go:build addontest

// Package sample is an addon used by tests and CI, built only with the build
// tag addontest and never shipped. It keeps items owned by an account,
// searchable by title and linkable to files and folders, and uses the parts
// of the contract most addons use.
package sample

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/quelquun667/orrby/internal/addon"
)

// ID is the sample addon's id.
const ID = "sample"

//go:embed migrations/*.sql
var migrations embed.FS

// Addon is the sample addon.
type Addon struct {
	mu   sync.Mutex
	host addon.Host
}

// New returns a sample addon, not started.
func New() *Addon { return &Addon{} }

var (
	_ addon.Addon      = (*Addon)(nil)
	_ addon.Router     = (*Addon)(nil)
	_ addon.LinkTarget = (*Addon)(nil)
	_ addon.Searcher   = (*Addon)(nil)
)

// Manifest describes the sample addon.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_sample_name",
		DescriptionKey: "addon_sample_description",
		Version:        "0.1.0",
		Tables: []addon.Table{
			{Name: "a_sample_items"},
			{Name: "a_sample_fts", Module: "fts5"},
		},
		Impact: func(ctx context.Context, q addon.Querier) ([]addon.Count, error) {
			var n int64
			if err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_sample_items`).Scan(&n); err != nil {
				return nil, err
			}
			return []addon.Count{{Key: "addon_sample_impact_items", N: n}}, nil
		},
	}
}

// Migrations returns the goose files of the sample addon.
func (a *Addon) Migrations() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the embed pattern above guarantees the directory
	}
	return sub
}

// Start keeps the Host.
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

// Item is one sample item, as the API returns it.
type Item struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// Handler serves GET /items (the caller's items), POST /items
// ({"title": "..."}), PUT /items/{id}/links/{node} (link the caller's item
// to a node they may read) and GET /items/{id}/links (its linked nodes as
// the caller sees them). Another account's item answers 404, as an item
// that does not exist.
func (a *Addon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /items", func(w http.ResponseWriter, r *http.Request) {
		h, caller, ok := a.caller(w, r)
		if !ok {
			return
		}
		items, err := list(r.Context(), h.DB(), caller.ID)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(items)
	})
	mux.HandleFunc("POST /items", func(w http.ResponseWriter, r *http.Request) {
		h, caller, ok := a.caller(w, r)
		if !ok {
			return
		}
		var in Item
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil || strings.TrimSpace(in.Title) == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		res, err := h.DB().ExecContext(r.Context(),
			`INSERT INTO a_sample_items (owner_id, title) VALUES (?, ?)`, int64(caller.ID), in.Title)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		in.ID, _ = res.LastInsertId()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(in)
	})
	mux.HandleFunc("PUT /items/{id}/links/{node}", func(w http.ResponseWriter, r *http.Request) {
		h, caller, ok := a.caller(w, r)
		if !ok || !a.owned(w, r, h, caller) {
			return
		}
		err := h.Links().Link(r.Context(), caller.ID, r.PathValue("id"), r.PathValue("node"))
		switch {
		case errors.Is(err, addon.ErrNotFound):
			http.Error(w, "not found", http.StatusNotFound)
		case err != nil:
			http.Error(w, "internal error", http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("GET /items/{id}/links", func(w http.ResponseWriter, r *http.Request) {
		h, caller, ok := a.caller(w, r)
		if !ok || !a.owned(w, r, h, caller) {
			return
		}
		nodes, err := h.Links().OfObject(r.Context(), caller.ID, r.PathValue("id"))
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(nodes)
	})
	return mux
}

// owned answers 404 unless the item {id} belongs to the caller.
func (a *Addon) owned(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) bool {
	var one int
	err := h.DB().QueryRowContext(r.Context(), `SELECT 1 FROM a_sample_items WHERE id = ? AND owner_id = ?`,
		r.PathValue("id"), int64(caller.ID)).Scan(&one)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		http.Error(w, "not found", http.StatusNotFound)
		return false
	case err != nil:
		http.Error(w, "internal error", http.StatusInternalServerError)
		return false
	}
	return true
}

func list(ctx context.Context, db *sql.DB, owner addon.UserID) ([]Item, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT id, title FROM a_sample_items WHERE owner_id = ? ORDER BY id`, int64(owner))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := []Item{}
	for rows.Next() {
		var it Item
		if err := rows.Scan(&it.ID, &it.Title); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func (a *Addon) caller(w http.ResponseWriter, r *http.Request) (addon.Host, addon.Account, bool) {
	h, err := a.h()
	if err != nil {
		http.Error(w, "stopped", http.StatusServiceUnavailable)
		return nil, addon.Account{}, false
	}
	caller, ok := h.Caller(r.Context())
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return nil, addon.Account{}, false
	}
	return h, caller, true
}

// LinkedObjects returns the items of objectIDs that viewer owns: an item is
// private to its owner.
func (a *Addon) LinkedObjects(ctx context.Context, viewer addon.UserID, objectIDs []string) (map[string]addon.LinkedObject, error) {
	h, err := a.h()
	if err != nil {
		return nil, err
	}
	// One query for any number of ids, whatever the links of other accounts:
	// the time of the answer must not tell how many there are. SQLite takes
	// at most 999 parameters by default, so the ids go by slices.
	const slice = 500
	out := map[string]addon.LinkedObject{}
	var ids []any
	for _, id := range objectIDs {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			ids = append(ids, n)
		}
	}
	for len(ids) > 0 {
		part := ids[:min(slice, len(ids))]
		ids = ids[len(part):]
		args := append([]any{int64(viewer)}, part...)
		rows, err := h.DB().QueryContext(ctx,
			`SELECT id, title FROM a_sample_items WHERE owner_id = ? AND id IN (?`+strings.Repeat(",?", len(part)-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var n int64
			var title string
			if err := rows.Scan(&n, &title); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out[strconv.FormatInt(n, 10)] = addon.LinkedObject{Title: title, Mine: true}
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Search finds viewer's items whose title contains query (3 characters or
// more, as the trigram index needs).
func (a *Addon) Search(ctx context.Context, viewer addon.UserID, query string, limit int) ([]addon.SearchResult, error) {
	h, err := a.h()
	if err != nil {
		return nil, err
	}
	if len([]rune(query)) < 3 || limit <= 0 {
		return nil, nil
	}
	rows, err := h.DB().QueryContext(ctx, `
		SELECT i.id, i.title FROM a_sample_fts f JOIN a_sample_items i ON i.id = f.rowid
		WHERE a_sample_fts MATCH ? AND i.owner_id = ? ORDER BY f.rank LIMIT ?`,
		`"`+strings.ReplaceAll(query, `"`, `""`)+`"`, int64(viewer), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []addon.SearchResult
	for rows.Next() {
		var id int64
		var title string
		if err := rows.Scan(&id, &title); err != nil {
			return nil, err
		}
		s := strconv.FormatInt(id, 10)
		out = append(out, addon.SearchResult{ObjectID: s, Title: title, Path: "/a/sample/" + s})
	}
	return out, rows.Err()
}
