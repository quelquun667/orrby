package addonhost

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/caldav"
	"github.com/quelquun667/orrby/internal/addons/calendar"
	"github.com/quelquun667/orrby/internal/addons/reminders"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/tasks"
)

// What the access rule costs and where it is read (#78, "Cost"), through
// the real core and the real addons: a CalDAV request, a task of the
// server, an apply whose rules cannot be read after it, the bounds of the
// preview, and what a PUT reads.

// countingCore is the real core, counting the readings of a rule the
// registry asks it for (AddonAllowed: up to three queries each).
type countingCore struct {
	*api.Server
	evals atomic.Int64
}

func (c *countingCore) AddonAllowed(ctx context.Context, userID int64, id string) (bool, error) {
	c.evals.Add(1)
	return c.Server.AddonAllowed(ctx, userID, id)
}

// calDAVAdmin is an installation where calendar, reminders and caldav run,
// behind a core that counts the readings of a rule.
type calDAVAdmin struct {
	*adminEnv
	core *countingCore
	dav  http.Handler
	sam  store.User
}

func newCalDAVAdmin(t *testing.T) *calDAVAdmin {
	t.Helper()
	e := newAdminEnv(t, calendar.New(), reminders.New(), caldav.New(), &fake{id: "notes"})
	srv, ok := e.reg.core.(*api.Server)
	if !ok {
		t.Fatalf("the core is a %T", e.reg.core)
	}
	// Set before any addon runs, so that no goroutine of theirs reads it.
	c := &countingCore{Server: srv}
	e.reg.core = c
	e.want(e.apply(e.admin, `{"changes":[{"id":"calendar","action":"add"},{"id":"reminders","action":"add"},
		{"id":"caldav","action":"add"},{"id":"notes","action":"add"}]}`), http.StatusOK)
	dav, state := e.reg.Route(caldav.ID)
	if state != api.AddonRunning || dav == nil {
		t.Fatalf("caldav: %v", state)
	}
	sam, err := store.New(e.db).GetUserByID(t.Context(), e.idOf("sam"))
	if err != nil {
		t.Fatal(err)
	}
	return &calDAVAdmin{adminEnv: e, core: c, dav: dav, sam: sam}
}

// ask sends a CalDAV request to the addon as sam with an API token, as the
// core's route does once its guard let sam in; it returns the status and
// the readings of a rule the addon caused.
func (c *calDAVAdmin) ask(method, path, depth string) (int, int64) {
	c.t.Helper()
	before := c.core.evals.Load()
	req := httptest.NewRequestWithContext(api.ContextWithAPIToken(c.t.Context(), c.sam), method, path, nil)
	req.Header.Set("Depth", depth)
	rec := httptest.NewRecorder()
	c.dav.ServeHTTP(rec, req)
	return rec.Code, c.core.evals.Load() - before
}

// A CalDAV request on one collection, or on one of its items, reads one
// rule past the route's guard (serveAddon's, one more): its component's,
// never the other source's. The calendar home lists each collection by its
// own rule. Without a rule (1.6.0), with rules set after the migration, and
// with the calendar closed to the account.
func TestCalDAVReadsOneRulePerCollection(t *testing.T) {
	c := newCalDAVAdmin(t)
	home := "/calendars/" + strconv.FormatInt(c.sam.ID, 10) + "/"
	check := func(name string, eventsStatus int) {
		t.Helper()
		for _, r := range []struct {
			method, path, depth string
			status              int
			evals               int64
		}{
			{"PROPFIND", home + "events/", "0", eventsStatus, 1},
			{"PROPFIND", home + "reminders/", "0", http.StatusMultiStatus, 1},
			{http.MethodGet, home + "reminders/none.ics", "0", http.StatusNotFound, 1},
			{"PROPFIND", home, "1", http.StatusMultiStatus, 2},
		} {
			if status, evals := c.ask(r.method, r.path, r.depth); status != r.status || evals != r.evals {
				t.Errorf("%s: %s %s: %d, %d readings of a rule; want %d, %d", name, r.method, r.path, status, evals, r.status, r.evals)
			}
		}
	}
	check("no rule", http.StatusMultiStatus)

	c.exec(`INSERT INTO groups (id, name) VALUES (7, 'Compta')`)
	c.exec(`INSERT INTO group_members (group_id, user_id) VALUES (7, ?)`, c.sam.ID)
	for id, body := range map[string]string{
		"calendar":  ruleBody(false, []int64{c.sam.ID}, nil),
		"reminders": ruleBody(false, nil, []int64{7}),
		"caldav":    ruleBody(false, []int64{c.sam.ID}, nil),
	} {
		c.want(c.putAccess(id, body), http.StatusOK)
	}
	check("rules that let sam in", http.StatusMultiStatus)

	c.want(c.putAccess("calendar", ruleBody(false, []int64{c.idOf("admin")}, nil)), http.StatusOK)
	check("the calendar closed to sam", http.StatusNotFound)
}

// A task without an owner is the server's (#78, R5): its kind runs whatever
// the rule of its component, which is not even read; an account's task
// still asks the rule, and an error reading it never runs the task.
func TestServerTaskRunsWhateverTheRule(t *testing.T) {
	database := testDB(t)
	ctx := t.Context()
	if _, err := database.ExecContext(ctx, `INSERT INTO users (id, username, is_admin) VALUES (1, 'alex', 0)`); err != nil {
		t.Fatal(err)
	}
	kind := &gateKind{started: make(chan int64, 4), release: make(chan struct{})}
	queue := tasks.New(tasks.Options{DB: database, Limit: 1})
	conv := &fake{id: "conv", start: func(_ context.Context, h addon.Host) error { return h.Tasks().Register(kind) }}
	sched := scheduler.New(scheduler.Options{MinBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	reg := New(Options{DB: database, Addons: []addon.Addon{conv}, Scheduler: sched, Tasks: queue,
		StartTimeout: 2 * time.Second, BackupDir: t.TempDir(), DrainTimeout: time.Second})
	t.Cleanup(func() {
		reg.Stop()
		_ = sched.Stop(context.Background())
	})
	markAdded(t, database, "conv")
	if err := reg.Boot(ctx, fakeCore{}); err != nil {
		t.Fatal(err)
	}
	h, ok := (*conv.host.Load()).(*host)
	if !ok {
		t.Fatal("conv has no host of the registry")
	}
	k := guardedKind{TaskKind: kind, h: h}
	run := func(owner addon.UserID) (bool, error) {
		before := kind.runs.Load()
		_, err := k.Run(ctx, addon.Task{ID: 1, Owner: owner, Kind: "conv.image", Params: []byte(`{"quick":1}`)}, func(float64) {})
		return kind.runs.Load() != before, err
	}
	for _, c := range []struct {
		name    string
		core    fakeCore
		account bool
	}{
		{"no rule (an installation from 1.6.0)", fakeCore{}, true},
		{"a rule that lets nobody in", fakeCore{closed: map[int64]map[string]bool{0: {"conv": true}, 1: {"conv": true}}}, false},
		{"a rule that cannot be read", fakeCore{err: errors.New("disk on fire")}, false},
	} {
		reg.core = c.core
		if ran, err := run(0); !ran || err != nil {
			t.Errorf("%s: the server's task: ran %v, %v; want it run", c.name, ran, err)
		}
		if ran, err := run(1); ran != c.account || (err == nil) != c.account {
			t.Errorf("%s: alex's task: ran %v, %v; want ran %v", c.name, ran, err, c.account)
		}
	}
}

// An apply whose changes are made answers 200 with the list even when the
// rules cannot be read after them (#78): each component's audience, and no
// access (null) on any; the components are added. On an installation from
// 1.6.0 (no rule) and with a rule set after the migration.
func TestApplyAnswersWhenTheRulesCannotBeRead(t *testing.T) {
	for _, withRule := range []bool{false, true} {
		e := newAdminEnv(t, &fake{id: "calendar"}, serverPlain{&fake{id: "ldap"}}, &fake{id: "notes"})
		if withRule {
			e.want(e.putAccess("calendar", ruleBody(false, []int64{e.idOf("sam")}, nil)), http.StatusOK)
		}
		e.exec(`DROP TABLE addon_access_entries`)
		rec := e.apply(e.admin, `{"changes":[{"id":"notes","action":"add"},{"id":"ldap","action":"add"}]}`)
		e.want(rec, http.StatusOK)
		var b struct {
			Addons []struct {
				ID       string          `json:"id"`
				Audience string          `json:"audience"`
				Access   json.RawMessage `json:"access"`
			} `json:"addons"`
		}
		e.decode(rec, &b)
		var got []string
		for _, a := range b.Addons {
			got = append(got, a.ID+" "+a.Audience+" "+string(a.Access))
		}
		if want := []string{"calendar people null", "ldap server null", "notes people null"}; !slices.Equal(got, want) {
			t.Errorf("rule %v: %v, want %v", withRule, got, want)
		}
		if n := count(t, e.db, `SELECT count(*) FROM addons WHERE id IN ('notes', 'ldap') AND state = 'added'`); n != 2 {
			t.Errorf("rule %v: %d components added, want 2", withRule, n)
		}
	}
}

// A preview naming more accounts and groups than a rule may hold is
// refused before its values are read or sorted: 422 entries:too_many, as
// PUT, even when they are no ids or all the same id; 200 values pass. On a
// component with a rule and on one without.
func TestPreviewRefusesTooManyEntriesFirst(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "calendar"}, &fake{id: "notes"})
	sam := strconv.FormatInt(e.idOf("sam"), 10)
	e.want(e.putAccess("calendar", ruleBody(false, []int64{e.idOf("sam")}, nil)), http.StatusOK)
	many := func(n int, values ...string) string {
		parts := []string{"everyone=false"}
		for i := range n {
			parts = append(parts, values[i%len(values)])
		}
		return strings.Join(parts, "&")
	}
	for _, id := range []string{"calendar", "notes"} {
		preview := func(query string) *httptest.ResponseRecorder {
			return e.do(http.MethodGet, "/api/v1/admin/addons/"+id+"/access/preview?"+query, "", e.admin)
		}
		for name, query := range map[string]string{
			"201 values that are no id":   many(201, "user=x"),
			"201 times the same account":  many(201, "user="+sam),
			"101 accounts and 100 groups": many(201, "user="+sam, "group=7"),
		} {
			rec := preview(query)
			e.wantError(rec, http.StatusUnprocessableEntity, "validation")
			if !strings.Contains(rec.Body.String(), `"entries":"too_many"`) {
				t.Errorf("%s, %s: %s", id, name, rec.Body)
			}
		}
		e.want(preview(many(200, "user="+sam)), http.StatusOK)
		e.wantError(preview(many(200, "user=x")), http.StatusBadRequest, "bad_request")
	}
}

// A PUT reads only the accounts and groups of the rule it replaces and of
// the one it stores (#78, "Cost"), never the whole directory under its
// write lock: an account and a group it does not name, rows the listing of
// every account cannot even read, do not fail it, and the journal still
// names a removed entry. On a component with a rule and on one without.
func TestPutReadsOnlyTheIDsOfItsRules(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "calendar"}, &fake{id: "notes"})
	sam, lee, kim := e.idOf("sam"), e.newUser("lee"), e.newUser("kim")
	e.exec(`INSERT INTO groups (id, name) VALUES (7, 'Compta'), (8, 'RH')`)
	e.want(e.putAccess("calendar", ruleBody(false, []int64{sam, lee}, []int64{7})), http.StatusOK)
	e.exec(`UPDATE users SET created_at = 'not a date' WHERE id = ?`, kim)
	e.exec(`UPDATE groups SET created_at = 'not a date' WHERE id = 8`)
	// The page reads every name: it fails on those rows.
	e.want(e.do(http.MethodGet, "/api/v1/admin/addons/calendar/access", "", e.admin), http.StatusInternalServerError)

	put := func(id, body, want string) {
		t.Helper()
		rec := e.putAccess(id, body)
		e.want(rec, http.StatusOK)
		var b accessBody
		e.decode(rec, &b)
		if got := b.summary(); got != want {
			t.Errorf("PUT %s %s: %s, want %s", id, body, got, want)
		}
	}
	lines := len(e.accessLines())
	put("calendar", ruleBody(false, []int64{lee}, nil), "chosen u:lee g: 1")
	if removed := strings.Join(e.accessLines()[lines:], "\n"); !strings.Contains(removed, "sam") || !strings.Contains(removed, "Compta") {
		t.Errorf("the journal of the removals:\n%s", removed)
	}
	put("notes", ruleBody(false, []int64{sam}, []int64{7}), "chosen u:sam g:Compta 1")
	put("notes", ruleBody(true, nil, nil), "everyone 4")
	e.wantError(e.putAccess("notes", ruleBody(false, []int64{9999}, nil)), http.StatusUnprocessableEntity, "validation")
}

// TestMeasureAccessCost measures, with 10 000 accounts, 300 groups and
// rules of 200 entries, a CalDAV request on a collection (the route's
// guard, then the addon), Administration's PUT of a rule and GET
// /admin/addons: p50 and p95. A measure, not a check: run it by hand.
//
//	ORRBY_MEASURE_ACCESS=1 go test -run TestMeasureAccessCost -count=1 -v ./internal/addonhost/
func TestMeasureAccessCost(t *testing.T) {
	if os.Getenv("ORRBY_MEASURE_ACCESS") == "" {
		t.Skip("a measure: set ORRBY_MEASURE_ACCESS=1")
	}
	c := newCalDAVAdmin(t)
	ctx := t.Context()
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for g := 1; g <= 300; g++ {
		exec(`INSERT INTO groups (id, name) VALUES (?, ?)`, g, "group"+strconv.Itoa(g))
	}
	for u := 1000; u < 11000; u++ {
		exec(`INSERT INTO users (id, username) VALUES (?, ?)`, u, "user"+strconv.Itoa(u))
		exec(`INSERT INTO group_members (group_id, user_id) VALUES (?, ?)`, u%300+1, u)
	}
	for g := 1; g <= 50; g++ {
		exec(`INSERT INTO group_members (group_id, user_id) VALUES (?, ?)`, g, c.sam.ID)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// 99 accounts (not sam), the group 50 (sam is in it), 100 groups sam
	// is not in: 200 entries, the most a rule holds.
	rule := func(first int64) string {
		var users, groups []int64
		for u := first; u < first+99; u++ {
			users = append(users, u)
		}
		groups = append(groups, 50)
		for g := int64(151); g <= 250; g++ {
			groups = append(groups, g)
		}
		return ruleBody(false, users, groups)
	}
	for _, id := range []string{"calendar", "reminders", "caldav", "notes"} {
		c.want(c.putAccess(id, rule(1000)), http.StatusOK)
	}
	measure := func(name string, n int, do func(i int)) {
		t.Helper()
		for i := range 20 {
			do(i)
		}
		d := make([]time.Duration, n)
		for i := range n {
			start := time.Now()
			do(i)
			d[i] = time.Since(start)
		}
		slices.Sort(d)
		t.Logf("measured: %s, %d requests: p50 %v, p95 %v", name, n, d[n/2], d[n*95/100])
	}
	events := "/calendars/" + strconv.FormatInt(c.sam.ID, 10) + "/events/"
	measure("CalDAV PROPFIND on a collection, the route's guard included", 1000, func(int) {
		if ok, err := c.core.Server.AddonAllowed(ctx, c.sam.ID, caldav.ID); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if status, _ := c.ask("PROPFIND", events, "0"); status != http.StatusMultiStatus {
			t.Fatal(status)
		}
	})
	measure("PUT /admin/addons/notes/access, 200 entries changed", 200, func(i int) {
		c.want(c.putAccess("notes", rule(1000+int64(i%2))), http.StatusOK)
	})
	measure("GET /admin/addons", 200, func(int) {
		c.want(c.do(http.MethodGet, "/api/v1/admin/addons", "", c.admin), http.StatusOK)
	})
}

// The calendar home asked alone (Depth 0) lists no collection, so it reads
// no rule past the route's guard (#78, "Cost"), with or without a rule.
func TestCalDAVHomeAloneReadsNoRule(t *testing.T) {
	c := newCalDAVAdmin(t)
	home := "/calendars/" + strconv.FormatInt(c.sam.ID, 10) + "/"
	if status, evals := c.ask("PROPFIND", home, "0"); status != http.StatusMultiStatus || evals != 0 {
		t.Errorf("no rule: PROPFIND %s Depth 0: %d, %d readings of a rule; want %d, 0", home, status, evals, http.StatusMultiStatus)
	}
	c.want(c.putAccess("calendar", ruleBody(false, []int64{c.idOf("admin")}, nil)), http.StatusOK)
	if status, evals := c.ask("PROPFIND", home, "0"); status != http.StatusMultiStatus || evals != 0 {
		t.Errorf("the calendar closed to sam: PROPFIND %s Depth 0: %d, %d readings of a rule; want %d, 0", home, status, evals, http.StatusMultiStatus)
	}
}

// A reading of the rules that fails halfway through the list, after a
// component's access was filled, leaves no access on any (#78): the page
// never shows one list read and the others missing. calendar (everyone) is
// filled without a query; the count of the people of notes' rule reads
// group_members.user_id, which is gone.
func TestApplyAnswersNoAccessWhenTheReadingFailsHalfway(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "calendar"}, serverPlain{&fake{id: "ldap"}}, &fake{id: "notes"})
	e.want(e.putAccess("notes", ruleBody(false, []int64{e.idOf("sam")}, nil)), http.StatusOK)
	e.exec(`ALTER TABLE group_members RENAME COLUMN user_id TO member_id`)
	e.want(e.do(http.MethodGet, "/api/v1/admin/addons", "", e.admin), http.StatusInternalServerError)
	rec := e.apply(e.admin, `{"changes":[{"id":"notes","action":"add"},{"id":"ldap","action":"add"}]}`)
	e.want(rec, http.StatusOK)
	var b struct {
		Addons []struct {
			ID       string          `json:"id"`
			Audience string          `json:"audience"`
			Access   json.RawMessage `json:"access"`
		} `json:"addons"`
	}
	e.decode(rec, &b)
	var got []string
	for _, a := range b.Addons {
		got = append(got, a.ID+" "+a.Audience+" "+string(a.Access))
	}
	if want := []string{"calendar people null", "ldap server null", "notes people null"}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if n := count(t, e.db, `SELECT count(*) FROM addons WHERE id IN ('notes', 'ldap') AND state = 'added'`); n != 2 {
		t.Errorf("%d components added, want 2", n)
	}
}
