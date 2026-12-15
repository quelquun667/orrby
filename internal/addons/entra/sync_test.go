package entra

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/entra/fakegraph"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/directory"
	"github.com/quelquun667/orrby/internal/inflight"
)

func TestManifest(t *testing.T) {
	m := New().Manifest()
	if m.ID != "entra" || !slices.Equal(m.Requires, []string{"sso"}) || !slices.Equal(m.Capabilities, []string{addon.CapDirectory}) ||
		!m.ForServer || m.Idle.Tasks != 1 || New().Migrations() != nil {
		t.Errorf("manifest %+v", m)
	}
	if addon.DirectoryKindOf(m.ID) != addon.DirectoryKindEntra {
		t.Error("the core does not see the entra kind")
	}
}

func TestLinkTenant(t *testing.T) {
	a := New()
	if tn, is := a.LinkTenant(); tn != "" || is != "" {
		t.Errorf("not started: %q %q", tn, is)
	}
	e := setup(t, tenantData(), baseSettings())
	if tn, is := e.a.LinkTenant(); tn != tenant || is != ssoIssuer {
		t.Errorf("LinkTenant = %q, %q", tn, is)
	}
	e.apply(t, Settings{Cloud: "global", TenantID: tenant, IntervalMinutes: 60})
	if tn, is := e.a.LinkTenant(); tn != "" || is != "" {
		t.Errorf("without an application: %q %q", tn, is)
	}
	_ = e.a.Stop(context.Background())
	e.apply2(t)
}

// apply2 checks that a stopped addon refuses new settings.
func (e *env) apply2(t *testing.T) {
	t.Helper()
	if err := e.a.Apply(context.Background(), json.RawMessage(`{}`)); err == nil {
		t.Error("a stopped addon took settings")
	}
	if tn, _ := e.a.LinkTenant(); tn != "" {
		t.Error("a stopped addon gives its tenant")
	}
}

func TestSyncStopsWhenSecretExpired(t *testing.T) {
	s := baseSettings()
	s.SecretExpiresOn = "2027-03-01"
	e := setup(t, tenantData(), s)
	e.h.Clock = time.Date(2027, 3, 1, 8, 0, 0, 0, time.UTC)
	syncFails(t, e, keySecretExpired)
	if n := e.f.Count(); n != 0 {
		t.Errorf("%d requests to Graph with an expired secret", n)
	}
	e.h.Tick("sync")
	e.h.Tick("sync")
	if n := len(e.dir.applied()); n != 0 {
		t.Fatalf("the task synced with an expired secret")
	}
	expiring := 0
	for _, ev := range e.dir.recorded() {
		if ev.Action == addon.DirectoryEntraSecretExpiring {
			expiring++
			if ev.Target != "2027-03-01" || ev.Reason != "expired" {
				t.Errorf("line %+v", ev)
			}
		}
	}
	if expiring != 1 {
		t.Errorf("%d expiring lines on one day", expiring)
	}
	if rec := e.call(t, http.MethodPost, "/sync", struct{}{}); rec.Code != http.StatusConflict || problemKey(t, rec) != "addon_entra_secret_expired" {
		t.Errorf("POST /sync: %d %s", rec.Code, rec.Body)
	}
	st, _ := e.a.statusNow(context.Background())
	if st.SecretExpiry != "expired" || st.LastError != keySecretExpired || !st.SecretSet {
		t.Errorf("status %+v", st)
	}

	// Soon: the line says so, and the sync runs.
	e.h.Clock = time.Date(2027, 2, 20, 8, 0, 0, 0, time.UTC)
	e.a.mu.Lock()
	e.a.lastRun = time.Time{}
	e.a.mu.Unlock()
	e.h.Tick("sync")
	evs := e.dir.recorded()
	if last := evs[len(evs)-1]; last.Action != addon.DirectoryEntraSecretExpiring || last.Reason != "soon" {
		t.Errorf("last line %+v", last)
	}
	if n := len(e.dir.applied()); n != 1 {
		t.Errorf("%d syncs with a secret that expires soon", n)
	}
}

func TestSecretClearedOnTenantChange(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	ctx := context.Background()
	if got, err := readSecret(ctx, e.h, e.a.settings, false); err != nil || got != secret {
		t.Fatalf("secret %q %v", got, err)
	}
	s := baseSettings()
	s.IntervalMinutes = 30
	e.apply(t, s)
	if _, err := readSecret(ctx, e.h, e.a.settings, false); err != nil {
		t.Fatal("the secret was erased by a change of interval")
	}
	for _, change := range []func(*Settings){
		func(s *Settings) { s.TenantID = "99999999-1111-4111-8111-111111111111" },
		func(s *Settings) { s.ClientID = "99999999-2222-4222-8222-222222222222" },
		func(s *Settings) { s.Cloud = "usgov" },
	} {
		if err := putSecret(ctx, e.h, baseSettings(), secret); err != nil {
			t.Fatal(err)
		}
		e.apply(t, baseSettings())
		s := baseSettings()
		change(&s)
		before := len(e.dir.recorded())
		e.apply(t, s)
		if _, err := e.h.Secrets().Get(ctx, secretField); err == nil {
			t.Errorf("secret kept after %+v", s)
		}
		evs := e.dir.recorded()
		if len(evs) != before+1 || evs[len(evs)-1].Action != addon.DirectoryEntraSecretCleared || evs[len(evs)-1].Reason != reasonSettingsChanged {
			t.Errorf("lines %+v", evs[before:])
		}
	}
}

func TestSecretRoutes(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	for _, bad := range []string{"", strings.Repeat("x", 1025), "line\nbreak"} {
		if rec := e.call(t, http.MethodPut, "/secret", map[string]string{"secret": bad}); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("secret %q: %d", bad, rec.Code)
		}
	}
	if rec := e.call(t, http.MethodPut, "/secret", map[string]string{"secret": "another-secret"}); rec.Code != http.StatusNoContent {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
	}
	evs := e.dir.recorded()
	if last := evs[len(evs)-1]; last.Action != addon.DirectoryEntraSecretSet || last.Target != "global" {
		t.Errorf("line %+v", last)
	}
	if rec := e.call(t, http.MethodDelete, "/secret", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE: %d", rec.Code)
	}
	evs = e.dir.recorded()
	if last := evs[len(evs)-1]; last.Action != addon.DirectoryEntraSecretCleared || last.Reason != reasonByHand {
		t.Errorf("line %+v", last)
	}
	e.apply(t, Settings{Cloud: "global", IntervalMinutes: 60})
	if rec := e.call(t, http.MethodPut, "/secret", map[string]string{"secret": "s"}); rec.Code != http.StatusConflict {
		t.Errorf("PUT without a tenant: %d", rec.Code)
	}
	e.h.CallerID = 2
	if rec := e.call(t, http.MethodGet, "/status", nil); rec.Code != http.StatusForbidden {
		t.Errorf("a non-administrator reads the status: %d", rec.Code)
	}
}

func TestSyncRoute(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	rec := e.call(t, http.MethodPost, "/sync", struct{}{})
	if rec.Code != http.StatusAccepted || strings.TrimSpace(rec.Body.String()) != `{"running":true}` {
		t.Fatalf("POST /sync: %d %s", rec.Code, rec.Body)
	}
	if n := len(e.dir.applied()); n != 1 {
		t.Fatalf("%d syncs", n)
	}
	evs := e.dir.recorded()
	if last := evs[len(evs)-1]; last.Action != addon.DirectorySyncRun || last.Report == nil {
		t.Errorf("line %+v", last)
	}
	e.a.mu.Lock()
	e.a.status.Running = true
	e.a.mu.Unlock()
	if rec := e.call(t, http.MethodPost, "/sync", struct{}{}); rec.Code != http.StatusConflict || problemKey(t, rec) != "addon_entra_sync_running" {
		t.Errorf("while running: %d %s", rec.Code, rec.Body)
	}
	e.apply(t, Settings{Cloud: "global", TenantID: tenant, ClientID: clientID, IntervalMinutes: 60})
	if rec := e.call(t, http.MethodPost, "/sync", struct{}{}); rec.Code != http.StatusConflict || problemKey(t, rec) != keyNotConfigured {
		t.Errorf("without a group: %d %s", rec.Code, rec.Body)
	}
}

// TestNoSecretInStatusOrLog: the client secret and the access token are
// never in the status, the journal, the errors, the answers nor the
// server's log, whatever happens.
func TestNoSecretInStatusOrLog(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	token := e.f.AccessToken()
	var texts []string
	keep := func(where, s string) { texts = append(texts, where+": "+s) }
	if _, err := e.a.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, step := range []func(){
		func() { e.f.Throttle(2) },
		func() { e.f.Unavailable(-1) },
		func() { e.f.Unavailable(0); e.f.Forbid("/v1.0/groups") },
		func() { e.f.SetTokenFault(fakegraph.TokenInvalid, "") },
		func() { e.f.SetTokenFault(fakegraph.TokenExpired, "") },
	} {
		step()
		e.a.mu.Lock()
		e.a.tests, e.a.searches = nil, nil
		e.a.mu.Unlock()
		_, err := e.a.Sync(context.Background())
		if err != nil {
			keep("error", err.Error())
		}
		for _, path := range []string{"/status", "/groups?q=Staff"} {
			keep(path, e.call(t, http.MethodGet, path, nil).Body.String())
		}
		keep("test", e.call(t, http.MethodPost, "/test", map[string]any{"settings": baseSettings()}).Body.String())
		keep("test with secret", e.call(t, http.MethodPost, "/test", map[string]any{"settings": baseSettings(), "secret": secret}).Body.String())
	}
	keep("put", e.call(t, http.MethodPut, "/secret", map[string]string{"secret": secret}).Body.String())
	keep("delete", e.call(t, http.MethodDelete, "/secret", nil).Body.String())
	st, _ := e.a.statusNow(context.Background())
	b, _ := json.Marshal(st)
	keep("status", string(b))
	keep("journal", eventsText(e.dir.recorded()))
	keep("log", e.log.String())
	settings, _ := json.Marshal(e.a.settings)
	keep("settings", string(settings))
	all := strings.Join(texts, "\n")
	mustNotHold(t, "what the addon showed", all, secret, token)
	if !strings.Contains(e.log.String(), "entra client secret set") {
		t.Error("the log was not captured")
	}
}

// TestTokenErrorNotLogged: Microsoft's text of a token error is never
// logged nor returned, and a redirect of the token endpoint is not
// followed.
func TestTokenErrorNotLogged(t *testing.T) {
	const marker = "MS-BODY-MARKER-91c2"
	e := setup(t, tenantData(), baseSettings())
	e.f.SetTokenFault(fakegraph.TokenInvalid, marker)
	_, err := e.a.Sync(context.Background())
	if keyOf(err) != keySecretWrong || codeOf(err) != "AADSTS7000215" {
		t.Fatalf("sync: %v", err)
	}
	e.h.Clock = time.Now().Add(2 * time.Hour)
	e.h.Tick("sync")
	rec := e.call(t, http.MethodPost, "/test", map[string]any{"settings": baseSettings()})
	var rep TestReport
	_ = json.Unmarshal(rec.Body.Bytes(), &rep)
	if rep.Step != 1 || rep.Key != keySecretWrong {
		t.Errorf("test %+v", rep)
	}
	st, _ := e.a.statusNow(context.Background())
	b, _ := json.Marshal(st)
	all := err.Error() + rec.Body.String() + string(b) + eventsText(e.dir.recorded()) + e.log.String()
	mustNotHold(t, "status, journal, log", all, marker, "Invalid client secret provided")
	if !strings.Contains(e.log.String(), "entra_secret_wrong") {
		t.Errorf("the log does not name the problem:\n%s", e.log.String())
	}

	e.f.SetTokenFault(fakegraph.TokenRedirect, "")
	_, err = e.a.Sync(context.Background())
	if keyOf(err) != keyBadAnswer || e.f.RedirectHits() != 0 || len(e.dir.applied()) != 0 {
		t.Errorf("redirect: %v, %d followed", err, e.f.RedirectHits())
	}
}

// TestSyncTenThousand: 10,000 people (104 of them guests, left out) and
// 1,000 groups, read whole and applied by the core's real
// directory.Apply in a SQLite base; the time of the apply is logged.
func TestSyncTenThousand(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("10,000 people: minutes under -race; run without -race to measure")
	}
	people, groups := fakegraph.Generate(10000, 1000, 104)
	s := Settings{Cloud: "global", TenantID: tenant, ClientID: clientID, Groups: ids(groups), IntervalMinutes: 60}
	e := setup(t, fakegraph.Options{Tenant: tenant, ClientID: clientID, Secret: secret, People: people, Groups: groups}, s)
	conn := openDB(t)
	gate := inflight.New()
	var applyTook time.Duration
	e.dir.apply = func(snap addon.Snapshot) (addon.SyncReport, error) {
		if rep := applyTx(t, conn, gate, snap, false); !rep.Held || !slices.Contains(rep.HeldFor, addon.HoldFirst) {
			t.Errorf("first sync not held: %+v", rep)
		}
		start := time.Now()
		rep := applyTx(t, conn, gate, snap, true)
		applyTook = time.Since(start)
		return rep, nil
	}
	start := time.Now()
	rep, err := e.a.Sync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("read and applied in %v (apply of the forced first sync: %v), %d requests", time.Since(start), applyTook, e.f.Count())
	if rep.Created != 9896 || rep.GroupsCreated != 1000 {
		t.Errorf("report %+v", rep)
	}
	if n := e.f.Count(); n != 1+1000+999+11 {
		t.Errorf("%d requests", n)
	}
}

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := db.Migrate(context.Background(), conn, dir, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	return conn
}

func applyTx(t *testing.T, conn *sql.DB, gate *inflight.Gate, snap addon.Snapshot, force bool) addon.SyncReport {
	t.Helper()
	tx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := directory.Apply(context.Background(), gate, tx, directory.KindEntra, snap, time.Now(), force)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return rep
}
