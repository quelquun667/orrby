package addonhost

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// What Administration > Components says while a change runs and when one
// fails half way, and the removal dialog of an addon whose count hangs.

// While a change starts or stops an addon, the list another admin reads
// shows it added, as its row says, not in error with "not started".
func TestAdminListDuringAChange(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	slow := &fake{id: "slow", start: func(context.Context, addon.Host) error {
		close(entered)
		<-release
		return nil
	}}
	e := newAdminEnv(t, slow)
	listed := func() adminAddon {
		rec := e.do(http.MethodGet, "/api/v1/admin/addons", "", e.admin)
		e.want(rec, http.StatusOK)
		return listOf(t, rec)["slow"]
	}

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- e.apply(e.admin, `{"changes":[{"id":"slow","action":"add"}]}`) }()
	<-entered
	if a := listed(); stateOfAddon(a) != "added" || a.LastError != nil {
		t.Errorf("while it starts: state %s, lastError %v", stateOfAddon(a), deref(a.LastError))
	}
	close(release)
	e.want(<-first, http.StatusOK)

	stopping := make(chan struct{})
	resume := make(chan struct{})
	slow.onStop = func() {
		close(stopping)
		<-resume
	}
	go func() { first <- e.apply(e.admin, `{"changes":[{"id":"slow","action":"remove"}]}`) }()
	<-stopping
	if a := listed(); stateOfAddon(a) != "added" || a.LastError != nil {
		t.Errorf("while it stops: state %s, lastError %v", stateOfAddon(a), deref(a.LastError))
	}
	close(resume)
	rec := <-first
	e.want(rec, http.StatusOK)
	if got := stateOfAddon(listOf(t, rec)["slow"]); got != "removed" {
		t.Fatalf("after the removal: %s", got)
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// messageOf reads the message of an error answer.
func messageOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct{ Message string } `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return body.Error.Message
}

// An apply that fails on its second change answers what the first did,
// which change failed and which did not run, and where the copy is; the
// log says the same.
func TestAdminApplyFailedSaysWhatWasDone(t *testing.T) {
	xa, za := &fake{id: "xa"}, &fake{id: "za"}
	e := newAdminEnv(t, xa, &fake{id: "ya", migrations: items("ya", "")}, za)
	e.want(e.apply(e.admin, `{"changes":[{"id":"ya","action":"add"}]}`), http.StatusOK)
	testHookBeforeErase = func() { e.exec(`CREATE TABLE a_ya_late (id INTEGER)`) }
	t.Cleanup(func() { testHookBeforeErase = nil })

	rec := e.apply(e.admin, e.erases(`{"id":"xa","action":"add"}`, e.erase("ya", "added"), `{"id":"za","action":"add"}`))
	e.wantError(rec, http.StatusInternalServerError, "internal")
	msg := messageOf(t, rec)
	for _, want := range []string{`"erase ya"`, "Done before it: xa running.", "Not run: add za.",
		"copied first to <data>/backups/orrby-before-addons-"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
	if logs := e.logs.String(); !strings.Contains(logs, `failed="erase ya"`) || !strings.Contains(logs, `not_run="add za"`) {
		t.Errorf("log:\n%s", logs)
	}
	if addonRow(t, e.db, "xa") != "added" || addonRow(t, e.db, "ya") != "removed" || addonRow(t, e.db, "za") != "" ||
		!tableExists(t, e.db, "a_ya_items") || za.started.Load() != 0 {
		t.Fatalf("rows xa %q ya %q za %q", addonRow(t, e.db, "xa"), addonRow(t, e.db, "ya"), addonRow(t, e.db, "za"))
	}
}

// When the database cannot be copied first, nothing changes, no data is
// erased, and the answer says so.
func TestAdminApplyWithoutACopyChangesNothing(t *testing.T) {
	xa := &fake{id: "xa"}
	e := newAdminEnv(t, xa, &fake{id: "ya", migrations: items("ya", "")})
	e.want(e.apply(e.admin, `{"changes":[{"id":"ya","action":"add"}]}`), http.StatusOK)
	// The backups directory is a file: no copy can be written.
	if err := os.RemoveAll(e.backups); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.backups, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	rec := e.apply(e.admin, e.erases(`{"id":"xa","action":"add"}`, e.erase("ya", "added")))
	e.wantError(rec, http.StatusInternalServerError, "internal")
	msg := messageOf(t, rec)
	for _, want := range []string{`"copy the database first"`, "Nothing was done before it.", "Not run: add xa, erase ya."} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
	if addonRow(t, e.db, "xa") != "" || xa.started.Load() != 0 || addonRow(t, e.db, "ya") != "added" ||
		!tableExists(t, e.db, "a_ya_items") {
		t.Fatalf("something changed without a copy: xa %q ya %q", addonRow(t, e.db, "xa"), addonRow(t, e.db, "ya"))
	}
}

// hangs is a fake whose own count of its data never returns until release
// is closed, whatever its context says.
type hangs struct {
	*fake
	release chan struct{}
}

func (h hangs) Manifest() addon.Manifest {
	m := h.fake.Manifest()
	m.Impact = func(context.Context, addon.Querier) ([]addon.Count, error) {
		<-h.release
		return []addon.Count{{Key: "addon_hang_impact_items", N: 1}}, nil
	}
	return m
}

// The removal dialog of an addon whose count hangs opens in time, with the
// core's counts and the uncounted warning.
func TestAdminImpactOfAHangingCount(t *testing.T) {
	h := hangs{&fake{id: "hang", migrations: items("hang", "")}, make(chan struct{})}
	e := newAdminEnv(t, h)
	t.Cleanup(func() { close(h.release) })
	e.reg.impact = 100 * time.Millisecond
	e.want(e.apply(e.admin, `{"changes":[{"id":"hang","action":"add"}]}`), http.StatusOK)
	e.exec(`INSERT INTO node_links (addon_id, object_id, space_id, node_gone_at) VALUES ('hang', '1', 1, 1)`)

	got := make(chan *httptest.ResponseRecorder, 1)
	go func() { got <- e.do(http.MethodGet, "/api/v1/admin/addons/hang/impact", "", e.admin) }()
	select {
	case rec := <-got:
		e.want(rec, http.StatusOK)
		want := `{"id":"hang","counts":[{"labelKey":"addons_impact_links","count":1}],` +
			`"warnings":["addons_impact_warning_uncounted"]}`
		if body := strings.TrimSpace(rec.Body.String()); body != want {
			t.Fatalf("impact:\n got %s\nwant %s", body, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the impact waited for the addon's count")
	}
}

// Adding back a removed addon sets its addedAt again; starting an addon in
// error again keeps it.
func TestAdminAddedAtOnAReAdd(t *testing.T) {
	var fails atomic.Bool
	fails.Store(true)
	xa := &fake{id: "xa", start: func(context.Context, addon.Host) error {
		if fails.Load() {
			return errors.New("boom")
		}
		return nil
	}}
	e := newAdminEnv(t, xa)
	addedAt := func() string {
		rec := e.do(http.MethodGet, "/api/v1/admin/addons", "", e.admin)
		e.want(rec, http.StatusOK)
		return deref(listOf(t, rec)["xa"].AddedAt)
	}
	e.want(e.apply(e.admin, `{"changes":[{"id":"xa","action":"add"}]}`), http.StatusOK)
	e.exec(`UPDATE addons SET added_at = 86400 WHERE id = 'xa'`)
	old := addedAt()
	fails.Store(false)
	e.want(e.apply(e.admin, `{"changes":[{"id":"xa","action":"add"}]}`), http.StatusOK)
	if got := addedAt(); got != old {
		t.Fatalf("started again after an error: addedAt %s, want %s kept", got, old)
	}
	e.want(e.apply(e.admin, `{"changes":[{"id":"xa","action":"remove"}]}`), http.StatusOK)
	e.want(e.apply(e.admin, `{"changes":[{"id":"xa","action":"add"}]}`), http.StatusOK)
	if got := addedAt(); got == old {
		t.Fatalf("added back after a removal: addedAt %s kept", got)
	}
}
