package addonhost

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// Cross-checks of the fixes of #118 with concurrency: the transaction of a
// count that overran its time, a change that fails or panics, a second
// change while the first runs.

// When the addon's count overruns its time the dialog answers, and the
// transaction it holds neither blocks the writers of the database nor stays
// open once the count returns.
func TestAdminImpactOfAHangingCountReleasesTheDatabase(t *testing.T) {
	h := hangs{&fake{id: "hang", migrations: items("hang", "")}, make(chan struct{})}
	e := newAdminEnv(t, h)
	e.reg.impact = 100 * time.Millisecond
	e.want(e.apply(e.admin, `{"changes":[{"id":"hang","action":"add"}]}`), http.StatusOK)
	rec := e.do(http.MethodGet, "/api/v1/admin/addons/hang/impact", "", e.admin)
	e.want(rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), "addons_impact_warning_uncounted") {
		t.Fatalf("no uncounted warning: %s", rec.Body)
	}

	// The count still hangs, the response is out: a write goes through.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err := e.db.ExecContext(ctx, `UPDATE addons SET last_error = NULL WHERE id = 'hang'`); err != nil {
		t.Fatalf("a write while the count hangs: %v", err)
	}

	// Once the count returns the transaction ends and its connection is
	// given back.
	close(h.release)
	deadline := time.Now().Add(3 * time.Second)
	for e.db.Stats().InUse != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("a connection is still in use after the count returned: %+v", e.db.Stats())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A second change is refused at once while the first runs, whatever the
// dialog of another addon is counting.
func TestAdminSecondApplyWhileImpactCounts(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	slow := &fake{id: "slow", start: func(context.Context, addon.Host) error {
		close(entered)
		<-release
		return nil
	}}
	h := hangs{&fake{id: "hang", migrations: items("hang", "")}, make(chan struct{})}
	other := &fake{id: "other"}
	e := newAdminEnv(t, slow, h, other)
	t.Cleanup(func() { close(h.release) })
	e.reg.impact = 300 * time.Millisecond
	e.want(e.apply(e.admin, `{"changes":[{"id":"hang","action":"add"}]}`), http.StatusOK)

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- e.apply(e.admin, `{"changes":[{"id":"slow","action":"add"}]}`) }()
	<-entered
	count := make(chan *httptest.ResponseRecorder, 1)
	go func() { count <- e.do(http.MethodGet, "/api/v1/admin/addons/hang/impact", "", e.admin) }()
	e.wantError(e.apply(e.admin, `{"changes":[{"id":"other","action":"add"}]}`), http.StatusConflict, "addon_busy")
	select {
	case rec := <-count:
		e.want(rec, http.StatusOK)
	case <-time.After(5 * time.Second):
		t.Fatal("the count waited for the change that runs")
	}
	close(release)
	e.want(<-first, http.StatusOK)
	if addonRow(t, e.db, "other") != "" || other.started.Load() != 0 {
		t.Fatal("the refused apply added its addon")
	}
}

// A start that panics ends the change: the list then says error with the
// reason, not "added" for ever (the entry is no longer being changed).
func TestAdminChangingEndsWhenAStartPanics(t *testing.T) {
	boom := &fake{id: "boom", start: func(context.Context, addon.Host) error { panic("kaboom") }}
	e := newAdminEnv(t, boom)
	e.want(e.apply(e.admin, `{"changes":[{"id":"boom","action":"add"}]}`), http.StatusOK)
	rec := e.do(http.MethodGet, "/api/v1/admin/addons", "", e.admin)
	e.want(rec, http.StatusOK)
	a := listOf(t, rec)["boom"]
	if stateOfAddon(a) != "error" || a.LastError == nil {
		t.Fatalf("after the change: state %s, lastError %v", stateOfAddon(a), deref(a.LastError))
	}
	if boom.started.Load() != 1 {
		t.Fatalf("started %d times", boom.started.Load())
	}
}

// Without a backup directory no copy can be taken: nothing changes and the
// answer says so, as when the copy itself fails.
func TestAdminApplyWithoutABackupDirectoryChangesNothing(t *testing.T) {
	xa := &fake{id: "xa"}
	e := newAdminEnv(t, xa)
	e.reg.backups = ""
	rec := e.apply(e.admin, `{"changes":[{"id":"xa","action":"add"}]}`)
	e.wantError(rec, http.StatusInternalServerError, "internal")
	msg := messageOf(t, rec)
	for _, want := range []string{`"copy the database first"`, "Nothing was done before it.", "Not run: add xa."} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
	if addonRow(t, e.db, "xa") != "" || xa.started.Load() != 0 {
		t.Fatal("something changed without a copy")
	}
}

// The count of an addon gets 5 seconds, as the removal dialog's contract
// says: a registry built with the defaults has no longer bound.
func TestAdminImpactCountIsBoundedToFiveSeconds(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "xa"})
	if e.reg.impact != 5*time.Second {
		t.Fatalf("the bound of an addon's count is %s, want 5s", e.reg.impact)
	}
}
