//go:build addontest

package addonhost

import (
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon/addontest/sample"
	"github.com/quelquun667/orrby/internal/addons/notes"
	"github.com/quelquun667/orrby/internal/db"
)

// The erase of a component removed with its data kept (#173), through the
// routes and against the real database: the counts first, the typed name,
// the copy taken before, and everything of the component gone in one
// transaction, the other components untouched.

// addonData is what the database holds of one addon.
type addonData struct {
	// Objects are the sqlite_master rows named a_<id>_ (tables, FTS shadow
	// tables, indexes, triggers).
	Objects, Links, Secrets int
	// Row is its addons.state, "" without a row; Settings its settings.
	Row, Settings string
}

func dataOf(t *testing.T, database *sql.DB, id string) addonData {
	t.Helper()
	prefix := "a_" + id + "_"
	d := addonData{
		Objects: count(t, database, `SELECT count(*) FROM sqlite_master WHERE substr(name, 1, ?) = ? OR substr(tbl_name, 1, ?) = ?`,
			len(prefix), prefix, len(prefix), prefix),
		Links: count(t, database, `SELECT count(*) FROM node_links WHERE addon_id = ?`, id),
		Secrets: count(t, database, `SELECT count(*) FROM secrets WHERE substr(name, 1, ?) = ?`,
			len("addon."+id+"."), "addon."+id+"."),
	}
	err := database.QueryRowContext(t.Context(), `SELECT state, settings FROM addons WHERE id = ?`, id).Scan(&d.Row, &d.Settings)
	if err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	return d
}

// statesOf reads the state of each addon in an AdminAddonsResponse ("" for
// null).
func statesOf(t *testing.T, body []byte) map[string]string {
	t.Helper()
	var resp struct {
		Addons []struct {
			ID    string  `json:"id"`
			State *string `json:"state"`
		} `json:"addons"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, a := range resp.Addons {
		out[a.ID] = ""
		if a.State != nil {
			out[a.ID] = *a.State
		}
	}
	return out
}

func (e *adminEnv) impactCounts(id string) map[string]int64 {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/admin/addons/"+id+"/impact", "", e.admin)
	e.want(rec, http.StatusOK)
	var body struct {
		Counts []struct {
			LabelKey string `json:"labelKey"`
			Count    int64  `json:"count"`
		} `json:"counts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		e.t.Fatal(err)
	}
	out := map[string]int64{}
	for _, c := range body.Counts {
		out[c.LabelKey] = c.Count
	}
	return out
}

// newRemovedEnv adds sample and notes, gives each items, links, a secret
// and settings, then removes both with their data kept.
func newRemovedEnv(t *testing.T) (e *adminEnv, schemaBefore []string) {
	t.Helper()
	e = newAdminEnv(t, sample.New(), notes.New(), &fake{id: "never"})
	schemaBefore = schema(t, e.db)
	e.want(e.apply(e.admin, `{"changes":[{"id":"notes","action":"add"},{"id":"sample","action":"add"}]}`), http.StatusOK)
	for _, title := range []string{"un", "deux", "trois"} {
		e.want(e.do(http.MethodPost, "/api/v1/addons/sample/items", `{"title":"`+title+`"}`, e.admin), http.StatusCreated)
	}
	for _, title := range []string{"Courses", "Idées"} {
		e.want(e.do(http.MethodPost, "/api/v1/addons/notes/notes", `{"title":"`+title+`","body":"lait et pain"}`, e.admin), http.StatusCreated)
	}
	e.exec(`INSERT INTO node_links (addon_id, object_id, space_id, node_gone_at) VALUES
		('sample', '1', 1, 1), ('sample', '2', 1, 1), ('notes', 'n1', 1, 1)`)
	// addon.samplex. is another addon's prefix: the erase of sample keeps it.
	e.exec(`INSERT INTO secrets (name, value) VALUES ('addon.sample.token', x'01'),
		('addon.notes.token', x'02'), ('addon.samplex.token', x'03')`)
	e.exec(`UPDATE addons SET settings = '{"color":"blue"}' WHERE id IN ('sample', 'notes')`)
	e.want(e.apply(e.admin, `{"changes":[{"id":"notes","action":"remove","data":"keep"},`+
		`{"id":"sample","action":"remove","data":"keep"}]}`), http.StatusOK)
	return e, schemaBefore
}

func TestEraseRemovedComponent(t *testing.T) {
	e, schemaBefore := newRemovedEnv(t)
	sampleKept, notesKept := dataOf(t, e.db, "sample"), dataOf(t, e.db, "notes")
	if sampleKept.Objects == 0 || sampleKept.Links != 2 || sampleKept.Secrets != 1 || sampleKept.Row != "removed" ||
		sampleKept.Settings != `{"color":"blue"}` {
		t.Fatalf("sample once removed: %+v", sampleKept)
	}
	shadows := count(t, e.db, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND substr(name, 1, 12) = 'a_notes_fts_'`)
	if shadows < 4 || notesKept.Links != 1 || notesKept.Secrets != 1 || notesKept.Row != "removed" {
		t.Fatalf("notes once removed: %+v, %d FTS shadow tables", notesKept, shadows)
	}

	// The counts first: the impact answers for a removed component.
	want := map[string]int64{"addon_sample_impact_items": 3, "addons_impact_links": 2, "addons_impact_secrets": 1}
	if got := e.impactCounts("sample"); !maps.Equal(got, want) {
		t.Fatalf("impact of the removed sample %v, want %v", got, want)
	}

	// A wrong typed name: 422, and nothing erased nor copied.
	copies := e.backupCount()
	for _, typed := range []string{"", "Sample", "sample ", "notes"} {
		e.wantError(e.apply(e.admin, `{"changes":[{"id":"sample","action":"remove","data":"erase","from":"removed","confirmName":`+
			strings.TrimSpace(mustJSON(t, typed))+`}]}`), http.StatusUnprocessableEntity, "addon_confirm_mismatch")
	}
	e.wantError(e.apply(e.admin, `{"changes":[{"id":"sample","action":"remove","data":"erase","from":"removed"}]}`),
		http.StatusUnprocessableEntity, "addon_confirm_mismatch")
	// Another change running: 409, nothing erased.
	e.reg.applying.Lock()
	rec := e.apply(e.admin, e.erases(e.erase("sample", "removed")))
	e.reg.applying.Unlock()
	e.wantError(rec, http.StatusConflict, "addon_busy")
	if got := dataOf(t, e.db, "sample"); got != sampleKept || e.backupCount() != copies {
		t.Fatalf("a refused erase changed something: %+v, %d copies (was %d)", got, e.backupCount(), copies)
	}

	// The erase: nothing of sample is left, notes is untouched, and sample
	// is as never added.
	namesBefore := e.backupNames()
	rec = e.apply(e.admin, e.erases(e.erase("sample", "removed")))
	e.want(rec, http.StatusOK)
	if states := statesOf(t, rec.Body.Bytes()); states["sample"] != "" || states["notes"] != "removed" {
		t.Fatalf("states after the erase: %v", states)
	}
	if got := dataOf(t, e.db, "sample"); got != (addonData{}) {
		t.Fatalf("left of sample after the erase: %+v", got)
	}
	if got := dataOf(t, e.db, "notes"); got != notesKept {
		t.Fatalf("notes changed by the erase of sample: %+v, was %+v", got, notesKept)
	}
	if n := count(t, e.db, `SELECT count(*) FROM secrets WHERE name = 'addon.samplex.token'`); n != 1 {
		t.Fatal("the erase of sample took the secret of addon.samplex.")
	}
	// One copy, taken before: it holds what the dialog counted.
	if e.backupCount() != copies+1 {
		t.Fatalf("%d copies, want %d", e.backupCount(), copies+1)
	}
	var taken []string
	for _, name := range e.backupNames() {
		if !slices.Contains(namesBefore, name) {
			taken = append(taken, name)
		}
	}
	if len(taken) != 1 {
		t.Fatalf("copies taken by the erase: %v", taken)
	}
	cp, err := db.Open(filepath.Join(e.backups, taken[0]))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cp.Close() }()
	if got := dataOf(t, cp, "sample"); got != sampleKept || count(t, cp, `SELECT count(*) FROM a_sample_items`) != 3 {
		t.Fatalf("the copy holds %+v of sample, want %+v", got, sampleKept)
	}
	// The log says who asked and what was done.
	logs := e.logs.String()
	for _, want := range []string{
		`msg="addon change requested" by="user admin (1)" changes="erase sample"`,
		`msg="addon data erased" addon=sample tables=7 links=2 secrets=1`,
		`msg="addon change applied" by="user admin (1)" changes="erase sample" results="sample absent" backup=`,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log lacks %q:\n%s", want, logs)
		}
	}

	// Erased, it is as never added: another erase is refused clearly,
	// without a copy, as for a component never added.
	copies = e.backupCount()
	e.wantError(e.apply(e.admin, e.erases(e.erase("sample", "removed"))), http.StatusConflict, "addon_no_data")
	e.wantError(e.apply(e.admin, `{"changes":[{"id":"never","action":"remove","data":"erase","from":"removed","confirmName":"never"}]}`),
		http.StatusConflict, "addon_no_data")
	// The whole plan is refused: notes, removed, is not erased with it.
	e.wantError(e.apply(e.admin, e.erases(e.erase("notes", "removed"), e.erase("never", "removed"))), http.StatusConflict, "addon_no_data")
	if e.backupCount() != copies || dataOf(t, e.db, "notes") != notesKept {
		t.Fatalf("a refused erase changed something: %d copies (was %d), notes %+v", e.backupCount(), copies, dataOf(t, e.db, "notes"))
	}
	if !strings.Contains(e.logs.String(), `msg="addon change refused" by="user admin (1)" changes="erase never"`) {
		t.Errorf("the refusal is not logged:\n%s", e.logs.String())
	}

	// Notes: its FTS table and the shadow tables go too, and the schema is
	// the one before any component was added.
	e.want(e.apply(e.admin, e.erases(e.erase("notes", "removed"))), http.StatusOK)
	if got := dataOf(t, e.db, "notes"); got != (addonData{}) {
		t.Fatalf("left of notes after the erase: %+v", got)
	}
	if got := schema(t, e.db); !slices.Equal(got, schemaBefore) {
		t.Fatalf("schema after both erases:\n%q\nwant\n%q", got, schemaBefore)
	}
	if e.backupCount() != copies+1 {
		t.Fatalf("%d copies, want %d", e.backupCount(), copies+1)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// An erase that fails half way (here: deleting the secrets) leaves the
// removed component whole: its tables, links, secrets and row are dropped
// in one transaction.
func TestEraseRemovedIsOneTransaction(t *testing.T) {
	e, _ := newRemovedEnv(t)
	kept := dataOf(t, e.db, "sample")
	copies := e.backupCount()
	testHookBeforeErase = func() {
		e.exec(`CREATE TRIGGER keep_secrets BEFORE DELETE ON secrets BEGIN SELECT RAISE(ABORT, 'kept'); END`)
	}
	t.Cleanup(func() { testHookBeforeErase = nil })
	rec := e.apply(e.admin, e.erases(e.erase("sample", "removed")))
	e.wantError(rec, http.StatusInternalServerError, "internal")
	if msg := messageOf(t, rec); !strings.Contains(msg, `"erase sample"`) {
		t.Errorf("message %q does not name the erase", msg)
	}
	if got := dataOf(t, e.db, "sample"); got != kept {
		t.Fatalf("a failed erase left %+v, want all of %+v", got, kept)
	}
	if e.backupCount() != copies+1 {
		t.Fatalf("%d copies, want the one taken before: %d", e.backupCount(), copies+1)
	}

	testHookBeforeErase = nil
	e.exec(`DROP TRIGGER keep_secrets`)
	e.want(e.apply(e.admin, e.erases(e.erase("sample", "removed"))), http.StatusOK)
	if got := dataOf(t, e.db, "sample"); got != (addonData{}) {
		t.Fatalf("left after the erase: %+v", got)
	}
}

// Without a copy of the database, a removed component is not erased.
func TestEraseRemovedNeedsACopy(t *testing.T) {
	e, _ := newRemovedEnv(t)
	kept := dataOf(t, e.db, "sample")
	if err := os.RemoveAll(e.backups); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.backups, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	rec := e.apply(e.admin, e.erases(e.erase("sample", "removed")))
	e.wantError(rec, http.StatusInternalServerError, "internal")
	if msg := messageOf(t, rec); !strings.Contains(msg, `"copy the database first"`) {
		t.Errorf("message %q", msg)
	}
	if got := dataOf(t, e.db, "sample"); got != kept {
		t.Fatalf("erased without a copy: %+v, was %+v", got, kept)
	}
}
