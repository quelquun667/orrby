package addonhost

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/storage"
)

// Administration > Components through the real API server and the real
// registry (#118): admins only, the typed name of an erase, two changes at
// once, an addon in error, the log of each change, and the answers against
// the web app's mock.

// syncBuffer is a log sink safe for concurrent writes.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// adminEnv is the API server with the registry as its addons, the admin
// "admin" and the non-admin "sam" signed in.
type adminEnv struct {
	t           *testing.T
	db          *sql.DB
	reg         *Registry
	h           http.Handler
	backups     string
	logs        *syncBuffer
	admin, user []*http.Cookie
}

func newAdminEnv(t *testing.T, addons ...addon.Addon) *adminEnv {
	t.Helper()
	e := &adminEnv{t: t, db: testDB(t), backups: t.TempDir(), logs: &syncBuffer{}}
	sched := scheduler.New(scheduler.Options{
		MinBackoff: time.Millisecond, MaxBackoff: time.Millisecond,
		OnTooManyPanics: func(owner string) { e.reg.TooManyPanics(owner) },
	})
	e.reg = New(Options{DB: e.db, Logger: slog.New(slog.NewTextHandler(e.logs, nil)), Addons: addons,
		Scheduler: sched, StartTimeout: 2 * time.Second, BackupDir: e.backups, DrainTimeout: time.Second})
	t.Cleanup(func() {
		e.reg.Stop()
		_ = sched.Stop(context.Background())
	})
	blobs, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{
		Logger: slog.New(slog.DiscardHandler), DB: e.db, MountsDir: t.TempDir(),
		PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, Storage: blobs,
		UploadDir: t.TempDir(), Addons: e.reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.reg.Boot(t.Context(), srv); err != nil {
		t.Fatal(err)
	}
	e.h = srv.Handler(fstest.MapFS{"200.html": {Data: []byte("<!doctype html>")}})

	rec := e.do(http.MethodPost, "/api/v1/setup", `{"admin":{"username":"admin","password":"owner-pass-first-1"},
		"audience":"personal","storage":{"mode":"managed","backend":"local","mounts":[]}}`, nil,
		"X-Setup-Code", srv.SetupCode())
	e.want(rec, http.StatusCreated)
	e.admin = rec.Result().Cookies()
	e.want(e.do(http.MethodPost, "/api/v1/admin/users",
		`{"username":"sam","password":"user-password-1","isAdmin":false}`, e.admin), http.StatusCreated)
	rec = e.do(http.MethodPost, "/api/v1/auth/login", `{"username":"sam","password":"user-password-1","remember":false}`, nil)
	e.want(rec, http.StatusOK)
	e.user = rec.Result().Cookies()
	return e
}

// do sends a request; it never calls t.Fatal, so goroutines may use it.
// Unsafe methods carry a same-origin Origin; hdr are extra header pairs.
func (e *adminEnv) do(method, target, body string, cookies []*http.Cookie, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(e.t.Context(), method, target, strings.NewReader(body))
	if method != http.MethodGet {
		req.Header.Set("Origin", "http://example.com")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *adminEnv) want(rec *httptest.ResponseRecorder, status int) {
	e.t.Helper()
	if rec.Code != status {
		e.t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body)
	}
}

// wantError checks the status and the error code.
func (e *adminEnv) wantError(rec *httptest.ResponseRecorder, status int, code string) {
	e.t.Helper()
	var body struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != status || body.Error.Code != code {
		e.t.Fatalf("got %d %q, want %d %q: %s", rec.Code, body.Error.Code, status, code, rec.Body)
	}
}

// adminAddon is AdminAddon as the tests read it.
type adminAddon struct {
	ID        string  `json:"id"`
	State     *string `json:"state"`
	LastError *string `json:"lastError"`
	AddedAt   *string `json:"addedAt"`
}

func listOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]adminAddon {
	t.Helper()
	var body struct {
		Addons []adminAddon `json:"addons"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	out := map[string]adminAddon{}
	for _, a := range body.Addons {
		out[a.ID] = a
	}
	return out
}

func stateOfAddon(a adminAddon) string {
	if a.State == nil {
		return "null"
	}
	return *a.State
}

func (e *adminEnv) apply(cookies []*http.Cookie, body string) *httptest.ResponseRecorder {
	return e.do(http.MethodPost, "/api/v1/admin/addons/apply", body, cookies)
}

func (e *adminEnv) backupCount() int {
	e.t.Helper()
	entries, err := os.ReadDir(e.backups)
	if err != nil {
		e.t.Fatal(err)
	}
	return len(entries)
}

// A non-admin gets 403 on every route, and their apply changes nothing; an
// admin's apply from another site is refused too (CSRF).
func TestAdminAddonsAreForAdminsOnly(t *testing.T) {
	x := &fake{id: "xa", migrations: items("xa", "")}
	e := newAdminEnv(t, x)
	e.wantError(e.do(http.MethodGet, "/api/v1/admin/addons", "", e.user), http.StatusForbidden, "forbidden")
	e.wantError(e.do(http.MethodGet, "/api/v1/admin/addons/xa/impact", "", e.user), http.StatusForbidden, "forbidden")
	e.wantError(e.apply(e.user, `{"changes":[{"id":"xa","action":"add"}]}`), http.StatusForbidden, "forbidden")
	e.wantError(e.do(http.MethodPost, "/api/v1/admin/addons/apply", `{"changes":[{"id":"xa","action":"add"}]}`,
		e.admin, "Origin", "https://evil.example"), http.StatusForbidden, "forbidden")
	e.wantError(e.do(http.MethodGet, "/api/v1/admin/addons", "", nil), http.StatusUnauthorized, "unauthenticated")
	if addonRow(t, e.db, "xa") != "" || x.started.Load() != 0 || e.backupCount() != 0 {
		t.Fatal("a refused apply changed something")
	}
	// The same requests as the admin go through.
	e.want(e.do(http.MethodGet, "/api/v1/admin/addons", "", e.admin), http.StatusOK)
	e.want(e.do(http.MethodGet, "/api/v1/admin/addons/xa/impact", "", e.admin), http.StatusOK)
	e.want(e.apply(e.admin, `{"changes":[{"id":"xa","action":"add"}]}`), http.StatusOK)
}

// The answers of the routes for the refusals of the contract.
func TestAdminAddonsRefusals(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "xa"})
	e.wantError(e.do(http.MethodGet, "/api/v1/admin/addons/nope/impact", "", e.admin), http.StatusNotFound, "addon_not_found")
	for _, tc := range []struct {
		body, code string
		status     int
	}{
		{`{"changes":[]}`, "bad_request", http.StatusBadRequest},
		{`{}`, "bad_request", http.StatusBadRequest},
		{`{"changes":[{"id":"xa","action":"add","extra":1}]}`, "bad_request", http.StatusBadRequest},
		{`{"changes":[{"id":"xa","action":"add"},{"id":"xa","action":"add"}]}`, "bad_request", http.StatusBadRequest},
		{`{"changes":[{"id":"xa","action":"add","data":"keep"}]}`, "bad_request", http.StatusBadRequest},
		{`{"changes":[{"id":"nope","action":"add"}]}`, "addon_not_found", http.StatusNotFound},
		{`{"changes":[{"id":"xa","action":"remove","data":"erase","from":"added","confirmName":"XA"}]}`, "addon_confirm_mismatch", http.StatusUnprocessableEntity},
	} {
		e.wantError(e.apply(e.admin, tc.body), tc.status, tc.code)
	}
	if addonRow(t, e.db, "xa") != "" {
		t.Fatal("a refused apply added the addon")
	}
}

// An erase without the addon's id as the typed name is refused with 422
// and changes nothing: the addon runs, its data and row stay, no copy.
func TestAdminApplyEraseNeedsTheName(t *testing.T) {
	x := &fake{id: "xa", migrations: items("xa", "")}
	e := newAdminEnv(t, routed{x})
	rec := e.apply(e.admin, `{"changes":[{"id":"xa","action":"add"}]}`)
	e.want(rec, http.StatusOK)
	if got := stateOfAddon(listOf(t, rec)["xa"]); got != "added" {
		t.Fatalf("state after add: %s", got)
	}
	if _, err := e.db.ExecContext(t.Context(), `INSERT INTO a_xa_items (id) VALUES (1), (2)`); err != nil {
		t.Fatal(err)
	}
	copies := e.backupCount()
	for _, change := range []string{
		`{"id":"xa","action":"remove","data":"erase","from":"added"}`,
		`{"id":"xa","action":"remove","data":"erase","from":"added","confirmName":""}`,
		`{"id":"xa","action":"remove","data":"erase","from":"added","confirmName":"Xa"}`,
		`{"id":"xa","action":"remove","data":"erase","from":"added","confirmName":"xa "}`,
		`{"id":"xa","action":"remove","data":"erase","from":"added","confirmName":"notes"}`,
	} {
		e.wantError(e.apply(e.admin, `{"changes":[`+change+`]}`), http.StatusUnprocessableEntity, "addon_confirm_mismatch")
		if _, state := e.reg.Route("xa"); state != api.AddonRunning {
			t.Fatalf("%s: the addon is %v", change, state)
		}
		if addonRow(t, e.db, "xa") != "added" || count(t, e.db, `SELECT count(*) FROM a_xa_items`) != 2 ||
			e.backupCount() != copies || x.stopped.Load() != 0 {
			t.Fatalf("%s: a refused erase changed something", change)
		}
	}
	if !strings.Contains(e.logs.String(), "addon change refused") {
		t.Fatal("the refused erase is not logged")
	}
	rec = e.apply(e.admin, e.erases(e.erase("xa", "added")))
	e.want(rec, http.StatusOK)
	if got := listOf(t, rec)["xa"]; got.State != nil || got.AddedAt != nil {
		t.Fatalf("after the erase: %s", rec.Body)
	}
	if tableExists(t, e.db, "a_xa_items") || addonRow(t, e.db, "xa") != "" {
		t.Fatal("the erase left the data")
	}
}

// Two applies at once: the second is refused with 409 at once while the
// first runs, and changes nothing; many at once never mix (run with -race):
// each answer is the state its own plan left.
func TestAdminApplyTwoAtOnce(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	slow := &fake{id: "slow", start: func(context.Context, addon.Host) error {
		close(entered)
		<-release
		return nil
	}}
	other := &fake{id: "other"}
	e := newAdminEnv(t, slow, other)

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- e.apply(e.admin, `{"changes":[{"id":"slow","action":"add"}]}`) }()
	<-entered
	e.wantError(e.apply(e.admin, `{"changes":[{"id":"other","action":"add"}]}`), http.StatusConflict, "addon_busy")
	// The list does not wait for the change.
	e.want(e.do(http.MethodGet, "/api/v1/admin/addons", "", e.admin), http.StatusOK)
	close(release)
	rec := <-first
	e.want(rec, http.StatusOK)
	got := listOf(t, rec)
	if stateOfAddon(got["slow"]) != "added" || stateOfAddon(got["other"]) != "null" {
		t.Fatalf("first apply answered %s", rec.Body)
	}
	if addonRow(t, e.db, "other") != "" || other.started.Load() != 0 {
		t.Fatal("the refused apply added its addon")
	}

	// Many at once, each adding or removing "other" (added once first, so
	// that a removal always leaves it "removed").
	e.want(e.apply(e.admin, `{"changes":[{"id":"other","action":"add"}]}`), http.StatusOK)
	const n = 12
	var wg sync.WaitGroup
	recs := make([]*httptest.ResponseRecorder, n)
	for i := range n {
		wg.Go(func() {
			if i%2 == 0 {
				recs[i] = e.apply(e.admin, `{"changes":[{"id":"other","action":"add"}]}`)
			} else {
				recs[i] = e.apply(e.admin, `{"changes":[{"id":"other","action":"remove"}]}`)
			}
		})
	}
	wg.Wait()
	ok := 0
	for i, rec := range recs {
		switch rec.Code {
		case http.StatusConflict:
		case http.StatusOK:
			ok++
			want := "added"
			if i%2 == 1 {
				want = "removed"
			}
			if got := stateOfAddon(listOf(t, rec)["other"]); got != want {
				t.Fatalf("apply %d answered %s, want %s: another change ran in between", i, got, want)
			}
		default:
			t.Fatalf("apply %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	if ok == 0 {
		t.Fatal("no apply went through")
	}
}

// An addon that fails to start is listed in error with its reason, the
// others run, and Orrby answers.
func TestAdminAddonInErrorIsListed(t *testing.T) {
	broken := &fake{id: "broken", start: func(context.Context, addon.Host) error { return errors.New("boom") }}
	fine := &fake{id: "fine"}
	e := newAdminEnv(t, broken, fine)
	rec := e.apply(e.admin, `{"changes":[{"id":"broken","action":"add"},{"id":"fine","action":"add"}]}`)
	e.want(rec, http.StatusOK)
	for _, r := range []*httptest.ResponseRecorder{rec, e.do(http.MethodGet, "/api/v1/admin/addons", "", e.admin)} {
		got := listOf(t, r)
		if stateOfAddon(got["broken"]) != "error" || got["broken"].LastError == nil || *got["broken"].LastError != "start: boom" {
			t.Fatalf("broken: %s", r.Body)
		}
		if stateOfAddon(got["fine"]) != "added" || got["fine"].LastError != nil {
			t.Fatalf("fine: %s", r.Body)
		}
	}
	// Removed with its data kept, it is listed as removed, without error.
	rec = e.apply(e.admin, `{"changes":[{"id":"broken","action":"remove","data":"keep"}]}`)
	e.want(rec, http.StatusOK)
	if got := listOf(t, rec)["broken"]; stateOfAddon(got) != "removed" || got.LastError != nil || got.AddedAt == nil {
		t.Fatalf("removed: %s", rec.Body)
	}
}

// Each apply is logged with who asked and what, and what it did.
func TestAdminApplyIsLogged(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "xa"}, &fake{id: "xb"})
	e.want(e.apply(e.admin, `{"changes":[{"id":"xa","action":"add"},{"id":"xb","action":"remove"}]}`), http.StatusOK)
	logs := e.logs.String()
	for _, want := range []string{
		`msg="addon change requested" by="user admin (1)" changes="add xa, remove xb"`,
		`msg="addon change applied" by="user admin (1)" changes="add xa, remove xb" results="xa running, xb absent (unchanged)" backup=`,
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("log without %s:\n%s", want, logs)
		}
	}
}

// keyPaths lists the JSON paths of v: "addons", "addons[].id"... An array
// gives its own path, then its objects' paths under "[]".
func keyPaths(prefix string, v any, out map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			out[p] = true
			keyPaths(p, child, out)
		}
	case []any:
		for _, child := range v {
			if _, ok := child.(map[string]any); ok {
				keyPaths(prefix+"[]", child, out)
			}
		}
	}
}

func sortedPaths(t *testing.T, body []byte) []string {
	t.Helper()
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	set := map[string]bool{}
	keyPaths("", v, set)
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// counted is a fake with a table and an Impact that counts its rows.
type counted struct{ *fake }

func (c counted) Manifest() addon.Manifest {
	m := c.fake.Manifest()
	m.Idle = addon.IdleCost{MemoryBytes: 1 << 20, Tasks: 1}
	m.Impact = func(ctx context.Context, q addon.Querier) ([]addon.Count, error) {
		var n int64
		err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_`+c.id+`_items`).Scan(&n)
		return []addon.Count{{Key: "addon_" + c.id + "_impact_items", N: n}}, err
	}
	return m
}

// The answers of the three routes have the JSON keys of the web app's mock
// (web/src/lib/api/mock-v02.ts): testdata/admin-addons-shape.json holds
// them, and web/src/lib/api/addons-admin-shape.test.ts checks the mock
// against the same file.
func TestAdminAddonsMatchTheMock(t *testing.T) {
	e := newAdminEnv(t, counted{&fake{id: "alpha", migrations: items("alpha", "")}}, &fake{id: "beta", requires: []string{"alpha"}})
	applied := e.apply(e.admin, `{"changes":[{"id":"alpha","action":"add"}]}`)
	e.want(applied, http.StatusOK)
	e.exec(`INSERT INTO a_alpha_items (id) VALUES (1)`)
	e.exec(`INSERT INTO node_links (addon_id, object_id, space_id, node_gone_at) VALUES ('alpha', '1', 1, 1)`)
	list := e.do(http.MethodGet, "/api/v1/admin/addons", "", e.admin)
	e.want(list, http.StatusOK)
	impact := e.do(http.MethodGet, "/api/v1/admin/addons/alpha/impact", "", e.admin)
	e.want(impact, http.StatusOK)

	got := map[string][]string{
		"GET /admin/addons":             sortedPaths(t, list.Body.Bytes()),
		"GET /admin/addons/{id}/impact": sortedPaths(t, impact.Body.Bytes()),
		"POST /admin/addons/apply":      sortedPaths(t, applied.Body.Bytes()),
	}
	raw, err := os.ReadFile("testdata/admin-addons-shape.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string][]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	for route, paths := range got {
		if !slices.Equal(paths, want[route]) {
			out, _ := json.MarshalIndent(got, "", "\t")
			t.Fatalf("%s: keys %q, want %q (the file holds the keys of types.ts); the routes answer:\n%s",
				route, paths, want[route], out)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("the file lists %d routes, the test %d", len(want), len(got))
	}
}

func (e *adminEnv) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.db.ExecContext(e.t.Context(), query, args...); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
}

// The impact of removing alpha: its count, its links, and the warnings for
// beta that requires it and for its task.
func TestAdminAddonImpact(t *testing.T) {
	e := newAdminEnv(t, counted{&fake{id: "alpha", migrations: items("alpha", "")}}, &fake{id: "beta", requires: []string{"alpha"}})
	impactOf := func() string {
		rec := e.do(http.MethodGet, "/api/v1/admin/addons/alpha/impact", "", e.admin)
		e.want(rec, http.StatusOK)
		return strings.TrimSpace(rec.Body.String())
	}
	// Never added: nothing to count, no table to read.
	if got := impactOf(); got != `{"id":"alpha","counts":[],"warnings":[]}` {
		t.Fatalf("never added: %s", got)
	}
	e.want(e.apply(e.admin, `{"changes":[{"id":"beta","action":"add"},{"id":"alpha","action":"add"}]}`), http.StatusOK)
	e.exec(`INSERT INTO a_alpha_items (id) VALUES (1), (2), (3)`)
	e.exec(`INSERT INTO node_links (addon_id, object_id, space_id, node_gone_at) VALUES ('alpha', '1', 1, 1), ('alpha', '2', 1, 1)`)
	want := `{"id":"alpha","counts":[{"labelKey":"addon_alpha_impact_items","count":3},{"labelKey":"addons_impact_links","count":2}],` +
		`"warnings":["addons_impact_warning_required","addons_impact_warning_tasks"]}`
	if got := impactOf(); got != want {
		t.Fatalf("added:\n got %s\nwant %s", got, want)
	}
}

// tooled is a fake that needs the Tools service.
type tooled struct{ *fake }

func (f tooled) Manifest() addon.Manifest {
	m := f.fake.Manifest()
	m.NeedsTools = true
	return m
}

// Without the Tools service (no client: ToolsAvailable is false), an added
// addon that needs it waits for it; the others are added.
func TestAdminAddonWaitingForTools(t *testing.T) {
	e := newAdminEnv(t, tooled{&fake{id: "video"}}, &fake{id: "plain"})
	rec := e.apply(e.admin, `{"changes":[{"id":"video","action":"add"},{"id":"plain","action":"add"}]}`)
	e.want(rec, http.StatusOK)
	var body struct {
		ToolsAvailable bool `json:"toolsAvailable"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.ToolsAvailable {
		t.Fatalf("toolsAvailable: %s", rec.Body)
	}
	got := listOf(t, rec)
	if stateOfAddon(got["video"]) != "waiting_tools" || got["video"].LastError != nil || stateOfAddon(got["plain"]) != "added" {
		t.Fatalf("states: %s", rec.Body)
	}
}

// requiredBy (1.13.0): an added component names the added components that
// need it, by the rule of the removal's impact: Requires, or RequiresAny
// while no other of its list runs. Never null; [] for one not added.
func TestAdminAddonsRequiredBy(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "calendar"}, &fake{id: "reminders"},
		anyFake{fake: &fake{id: "caldav"}, any: []string{"calendar", "reminders"}},
		&fake{id: "sso"}, &fake{id: "entra", requires: []string{"sso"}})
	read := func(rec *httptest.ResponseRecorder) map[string][]string {
		t.Helper()
		e.want(rec, http.StatusOK)
		if strings.Contains(rec.Body.String(), `"requiredBy":null`) {
			t.Fatalf("a null requiredBy: %s", rec.Body)
		}
		var body struct {
			Addons []struct {
				ID         string   `json:"id"`
				RequiredBy []string `json:"requiredBy"`
			} `json:"addons"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %s: %v", rec.Body, err)
		}
		out := map[string][]string{}
		for _, a := range body.Addons {
			if a.RequiredBy == nil {
				t.Fatalf("%s: no requiredBy in %s", a.ID, rec.Body)
			}
			out[a.ID] = a.RequiredBy
		}
		return out
	}
	list := func() map[string][]string {
		return read(e.do(http.MethodGet, "/api/v1/admin/addons", "", e.admin))
	}
	check := func(step string, got map[string][]string, want map[string][]string) {
		t.Helper()
		for _, id := range []string{"calendar", "reminders", "caldav", "sso", "entra"} {
			if !slices.Equal(got[id], want[id]) {
				t.Errorf("%s: %s requiredBy %q, want %q", step, id, got[id], want[id])
			}
		}
	}
	none := []string{}
	check("never added", list(), map[string][]string{"calendar": none, "reminders": none, "caldav": none, "sso": none, "entra": none})

	// Calendar alone: CalDAV needs it. SSO with Entra ID: Entra ID needs it. The apply answers the same.
	applied := read(e.apply(e.admin, `{"changes":[{"id":"calendar","action":"add"},{"id":"caldav","action":"add"},{"id":"sso","action":"add"},{"id":"entra","action":"add"}]}`))
	want := map[string][]string{"calendar": {"caldav"}, "reminders": none, "caldav": none, "sso": {"entra"}, "entra": none}
	check("calendar alone (apply)", applied, want)
	check("calendar alone", list(), want)

	// Calendar and Reminders: CalDAV keeps the other one, so neither is needed.
	e.want(e.apply(e.admin, `{"changes":[{"id":"reminders","action":"add"}]}`), http.StatusOK)
	check("calendar and reminders", list(), map[string][]string{"calendar": none, "reminders": none, "caldav": none, "sso": {"entra"}, "entra": none})

	// Reminders removed with its data kept: it is not added, and Calendar is needed again.
	e.want(e.apply(e.admin, `{"changes":[{"id":"reminders","action":"remove","data":"keep"}]}`), http.StatusOK)
	check("reminders removed", list(), want)
}
