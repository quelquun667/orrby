package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
)

// The customizable home page (#138): the layout GET /home sends and
// PUT /home/layout saves (HomeLayout in web/src/lib/api/types.ts), kept per
// account in user_prefs under the key home.layout. An account that never
// saved one gets the default layout of the setup's audience.

// homeLayoutPref is the user_prefs key of the home layout.
const homeLayoutPref = "home.layout"

// homeLayoutMaxBlocks bounds the blocks of PUT /home/layout.
const homeLayoutMaxBlocks = 50

// homeBlockJSON is one block of the home page, in display order.
type homeBlockJSON struct {
	ID     string `json:"id"`
	Hidden bool   `json:"hidden"`
}

type homeLayoutJSON struct {
	Template string          `json:"template"`
	Blocks   []homeBlockJSON `json:"blocks"`
}

// homeTemplates lists every block of each template, in its order, hidden or
// not. It must match HOME_TEMPLATES in types.ts. A block added in a later
// version goes into both templates at its default spot. "devices" (v0.5)
// belongs to the Devices component: the web app draws it, and offers it in
// Customize, only while the component is added; the server keeps it in the
// layout either way, so the place the person gave it survives removing and
// adding the component.
var homeTemplates = map[string][]homeBlockJSON{
	"personal": {
		{ID: "space"},
		{ID: "devices"},
		{ID: "recent"},
		{ID: "favorites"},
		{ID: "teamSpaces", Hidden: true},
		{ID: "quota", Hidden: true},
	},
	"team": {
		{ID: "teamSpaces"},
		{ID: "quota"},
		{ID: "recent"},
		{ID: "favorites"},
		{ID: "space", Hidden: true},
		{ID: "devices", Hidden: true},
	},
}

// defaultHomeLayout is the layout of template ("personal" or "team"), as a
// copy the caller may change; anything else gets the personal one.
func defaultHomeLayout(template string) homeLayoutJSON {
	blocks, ok := homeTemplates[template]
	if !ok {
		template, blocks = "personal", homeTemplates["personal"]
	}
	return homeLayoutJSON{Template: template, Blocks: append([]homeBlockJSON(nil), blocks...)}
}

// normalizeHomeLayout applies the rules of PUT /home/layout to blocks for
// template (which must be a key of homeTemplates): an unknown id is
// dropped, a duplicate keeps its first place, and a known block left out is
// put back right after the block that precedes it in the template (first
// when none does), hidden or not as the template says. The same rules read
// a stored layout, so one saved before a block existed still lists it.
func normalizeHomeLayout(template string, blocks []homeBlockJSON) homeLayoutJSON {
	order := homeTemplates[template]
	known := func(id string) bool {
		return slices.ContainsFunc(order, func(b homeBlockJSON) bool { return b.ID == id })
	}
	out := make([]homeBlockJSON, 0, len(order))
	has := func(id string) bool {
		return slices.ContainsFunc(out, func(b homeBlockJSON) bool { return b.ID == id })
	}
	for _, b := range blocks {
		if known(b.ID) && !has(b.ID) {
			out = append(out, b)
		}
	}
	for i, b := range order {
		if has(b.ID) {
			continue
		}
		at := 0
		for j := i - 1; j >= 0; j-- {
			if k := slices.IndexFunc(out, func(o homeBlockJSON) bool { return o.ID == order[j].ID }); k >= 0 {
				at = k + 1
				break
			}
		}
		out = slices.Insert(out, at, b)
	}
	return homeLayoutJSON{Template: template, Blocks: out}
}

// homeLayoutOf is u's layout: the saved one, read again with today's
// blocks, or the default of audience. A saved value this version cannot
// read (a template it does not know, after a downgrade) gives the default
// too, and stays stored.
func (s *Server) homeLayoutOf(ctx context.Context, user int64, audience string) (homeLayoutJSON, error) {
	raw, err := s.q.GetUserPref(ctx, store.GetUserPrefParams{UserID: user, Key: homeLayoutPref})
	if errors.Is(err, sql.ErrNoRows) {
		return defaultHomeLayout(audience), nil
	}
	if err != nil {
		return homeLayoutJSON{}, fmt.Errorf("home layout of %d: %w", user, err)
	}
	var saved homeLayoutJSON
	if err := json.Unmarshal([]byte(raw), &saved); err != nil || homeTemplates[saved.Template] == nil {
		s.logger.WarnContext(ctx, "home: saved layout not readable, default used", "user_id", user)
		return defaultHomeLayout(audience), nil
	}
	return normalizeHomeLayout(saved.Template, saved.Blocks), nil
}

// putHomeLayout: PUT /home/layout (HomeLayoutRequest, answers HomeLayout as
// stored). A field other than template and blocks is ignored, like the
// fields of a block other than id and hidden: a later client may send more.
func (s *Server) putHomeLayout(w http.ResponseWriter, r *http.Request) {
	var raw map[string]json.RawMessage
	if !decodeAnyJSON(w, r, &raw) {
		return
	}
	fields := map[string]string{}
	var template string
	switch v, ok := raw["template"]; {
	case !ok: // null is a template of the wrong type, as in the mock
		fields["template"] = auth.FieldRequired
	case json.Unmarshal(v, &template) != nil || homeTemplates[template] == nil:
		fields["template"] = auth.FieldInvalid
	}
	blocks, ok := homeBlocksOf(raw["blocks"])
	if !ok {
		fields["blocks"] = auth.FieldInvalid
	}
	if len(fields) > 0 {
		writeValidation(w, "Some fields are not valid.", fields)
		return
	}
	layout := normalizeHomeLayout(template, blocks)
	value, err := json.Marshal(layout)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u := currentSession(r).user
	err = s.q.SetUserPref(r.Context(), store.SetUserPrefParams{
		UserID: u.ID, Key: homeLayoutPref, Value: string(value), UpdatedAt: s.now().Unix(),
	})
	if err != nil {
		s.internalError(w, r, fmt.Errorf("save home layout of %d: %w", u.ID, err))
		return
	}
	// The next GET /home, in this browser or another, sends the new layout
	// at once instead of a kept answer.
	s.homeMemo.forget(u.ID)
	writeJSON(w, http.StatusOK, layout)
}

// homeBlocksOf reads the blocks of PUT /home/layout: a list of at most
// homeLayoutMaxBlocks objects, each with a string id and a boolean hidden.
func homeBlocksOf(v json.RawMessage) ([]homeBlockJSON, bool) {
	var items []map[string]json.RawMessage
	if v == nil || isJSONNull(v) || json.Unmarshal(v, &items) != nil || len(items) > homeLayoutMaxBlocks {
		return nil, false
	}
	blocks := make([]homeBlockJSON, 0, len(items))
	for _, it := range items {
		var b homeBlockJSON
		id, hidden := it["id"], it["hidden"]
		if it == nil || isJSONNull(id) || isJSONNull(hidden) ||
			json.Unmarshal(id, &b.ID) != nil || json.Unmarshal(hidden, &b.Hidden) != nil {
			return nil, false
		}
		blocks = append(blocks, b)
	}
	return blocks, true
}

// isJSONNull reports whether v is the JSON null (or nothing at all, for a
// missing field read from a map).
func isJSONNull(v json.RawMessage) bool {
	return v == nil || bytes.Equal(bytes.TrimSpace(v), []byte("null"))
}

// decodeAnyJSON is decodeJSON without the refusal of unknown fields, for a
// body read field by field; a null body reads as an empty object.
func decodeAnyJSON(w http.ResponseWriter, r *http.Request, v *map[string]json.RawMessage) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	err := dec.Decode(v)
	if err == nil && dec.More() {
		err = errors.New("trailing data")
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "The request body is not valid JSON for this endpoint.")
		return false
	}
	return true
}
