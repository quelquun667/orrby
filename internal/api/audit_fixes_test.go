package api

import (
	"context"
	"database/sql"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
)

// A name that starts with orrby_ is no token: the group, the member and the
// space are created and logged (owner's decision, 2026-11-25).
func TestAuditNamesStartingWithTheTokenPrefix(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/groups", map[string]any{"name": "orrby_team"}, withCookie(admin)), http.StatusCreated)
	bob := e.createUser(admin, "orrby_bob", false)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/groups", map[string]any{"name": "RH", "memberIds": []int64{bob}}, withCookie(admin)),
		http.StatusCreated)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/spaces", map[string]any{"name": "orrby_projets"}, withCookie(admin)), http.StatusCreated)
	for _, want := range []string{
		`action = 'group.create' AND details LIKE '%"orrby_team"%'`,
		`action = 'group.member_add' AND details LIKE '%"orrby_bob"%'`,
		`action = 'space.create' AND details LIKE '%"orrby_projets"%'`,
	} {
		if e.count(`SELECT count(*) FROM audit_log WHERE `+want) != 1 {
			t.Errorf("no line where %s", want)
		}
	}
}

// Every field of the export is quoted, and a field that starts with a
// formula sign, once its leading spaces are set aside, gets a quote first.
func TestAuditExportQuotesEveryField(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	labels := []string{"x;=4+4", " =1+1", "@cmd", "plain"}
	for _, l := range labels {
		e.exec(`INSERT INTO audit_log (at, action, target_kind, target_id, target_label) VALUES (?, 'group.create', 'group', '7', ?)`,
			e.clock.Unix(), l)
	}
	rec := e.do(http.MethodGet, "/api/v1/admin/audit.csv", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	body := rec.Body.String()
	for _, want := range []string{`"x;=4+4"`, `"' =1+1"`, `"'@cmd"`, `"plain"`, `"id","at","actor_id"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the export lacks %s:\n%s", want, body)
		}
	}
	for _, line := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
		if !strings.HasPrefix(line, `"`) || !strings.HasSuffix(line, `"`) {
			t.Errorf("a line with a field out of quotes: %s", line)
		}
	}
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range rows[1:] {
		got[r[7]] = true
	}
	for _, want := range []string{"x;=4+4", "' =1+1", "'@cmd", "plain"} {
		if !got[want] {
			t.Errorf("target %q not read back: %v", want, got)
		}
	}
}

// The right to create links, of a group and of a person, is logged; every
// line born of a request has the client's address.
func TestAuditLinkPermissionChanges(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/groups", map[string]any{"name": "RH"}, withCookie(admin)), http.StatusCreated)
	gid := e.count(`SELECT id FROM groups WHERE name = 'RH'`)
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/groups/"+strconv.Itoa(gid), map[string]any{"linkPermission": "forbidden"},
		withCookie(admin)), http.StatusOK)
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"linkPermission": "allowed"}, withCookie(admin)), http.StatusOK)
	// The same value again writes nothing.
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"linkPermission": "allowed"}, withCookie(admin)), http.StatusOK)
	for _, want := range []string{
		`action = 'group.update' AND target_label = 'RH' AND details = '{"new":"forbidden","old":"default","setting":"link_permission"}'`,
		`action = 'user.update' AND target_label = 'alex' AND details = '{"new":"allowed","old":"default","setting":"link_permission"}'`,
	} {
		if n := e.count(`SELECT count(*) FROM audit_log WHERE ` + want); n != 1 {
			t.Errorf("%d lines where %s", n, want)
		}
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE ip = ''`); n != 0 {
		t.Errorf("%d lines without an address", n)
	}
}

// Signing out and making new recovery codes are logged.
func TestAuditSignOutAndRecoveryCodes(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	_, codes := e.enable(alex)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/2fa/recovery-codes", map[string]any{"password": userPassword, "code": codes[0]},
		withCookie(alex)), http.StatusOK)
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'auth.two_factor_on' AND actor_name = 'alex'
		AND details = '{"reason":"recovery_codes"}' AND ip <> ''`); n != 1 {
		t.Errorf("recovery codes: %d lines", n)
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/logout", nil, withCookie(alex)), http.StatusNoContent)
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'auth.logout' AND actor_name = 'alex' AND target_label = 'alex' AND ip <> ''`); n != 1 {
		t.Errorf("sign-out: %d lines", n)
	}
	// Signing out again, with a session already gone, logs nothing more.
	wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/logout", nil, withCookie(alex)), http.StatusNoContent)
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'auth.logout'`); n != 1 {
		t.Errorf("sign-out twice: %d lines", n)
	}
}

// A refused upload: in a personal space its extension only; in a team or
// a mounted space its name too; through a drop link, no actor, the link as
// its target and the visitor's address.
func TestRefusedUploadLines(t *testing.T) {
	alex := store.User{ID: 4, Username: "alex"}
	personal := store.Space{ID: 2, Name: "alex", Type: "managed", OwnerID: sql.NullInt64{Int64: 4, Valid: true}}
	team := store.Space{ID: 3, Name: "Projets", Type: "managed"}
	mounted := store.Space{ID: 5, Name: "NAS", Type: "mounted"}
	ev := refusedUploadEvent(refusedUpload{user: alex, sp: personal, name: "Bilan santé.EXE", size: 10}, refusedFileType)
	if _, ok := ev.Details["name"]; ok || ev.Details["kind"] != ".exe" || ev.Actor.ID != 4 || ev.SpaceID != 2 {
		t.Errorf("personal space: %+v", ev)
	}
	for _, sp := range []store.Space{team, mounted} {
		ev = refusedUploadEvent(refusedUpload{user: alex, sp: sp, name: "devis.exe", size: 10}, refusedFileType)
		if ev.Details["name"] != "devis.exe" || ev.Details["kind"] != ".exe" {
			t.Errorf("%s: %+v", sp.Name, ev)
		}
	}
	// No space read: nothing that could be personal.
	if ev = refusedUploadEvent(refusedUpload{user: alex, name: "a.exe"}, refusedQuota); ev.Details["name"] != nil {
		t.Errorf("no space: %+v", ev)
	}
	link := &linkView{row: store.ShareLink{ID: 9}, creator: alex, item: &store.Node{Name: "Dépôts"}}
	ev = refusedUploadEvent(refusedUpload{user: alex, link: link, sp: team, name: "x.exe"}, refusedFileType)
	if ev.Actor != (audit.Actor{}) || ev.Target != (audit.Target{Kind: audit.TargetLink, ID: "9", Label: "Dépôts"}) {
		t.Errorf("drop link: %+v", ev)
	}

	e := newEnv(t)
	e.setupAdmin()
	ctx := context.WithValue(t.Context(), clientIPKey{}, "192.0.2.9")
	e.srv.noteRefused(ctx, refusedUpload{link: link, sp: store.Space{}, name: "x.exe", size: 3}, errFileTypeBlocked)
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'upload.refused' AND actor_id IS NULL AND actor_name = ''
		AND target_kind = 'link' AND target_id = '9' AND ip = '192.0.2.9' AND details NOT LIKE '%x.exe%'`); n != 1 {
		t.Errorf("drop link line: %d", n)
	}
}

// A mounted space's access entries and its new name are told.
func TestMountChangeEvents(t *testing.T) {
	pn := principalNames{users: map[int64]string{}, groups: map[int64]string{2: "RH"}}
	before := spaceAudit{space: store.Space{ID: 5, Name: "NAS", Type: "mounted"}, root: map[aclKey]string{}}
	after := spaceAudit{space: store.Space{ID: 5, Name: "Archives", Type: "mounted"}, root: map[aclKey]string{{group: true, id: 2}: "write"}}
	evs := mountChangeEvents(audit.MountUpdate, before, after, pn)
	if len(evs) != 2 || evs[0].Details["old_name"] != "NAS" || evs[0].Details["new_name"] != "Archives" ||
		evs[1].Action != audit.SpaceAccess || evs[1].Details["new_level"] != "write" || evs[1].SpaceID != 5 {
		t.Errorf("events = %+v", evs)
	}
	if evs = mountChangeEvents(audit.MountAdd, spaceAudit{}, after, pn); len(evs) != 2 || evs[0].Details["old_name"] != nil {
		t.Errorf("added: %+v", evs)
	}
}

// A lowered retention takes effect 7 days later; a raised one at once.
func TestAuditRetentionLoweringWaits(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	start := e.clock
	e.exec(`INSERT INTO audit_log (at, action, details) VALUES (?, 'auth.login_failed', '{"reason":"unknown_name"}')`,
		start.AddDate(0, 0, -100).Unix())
	old := func() int {
		return e.count(`SELECT count(*) FROM audit_log WHERE at < ?`, start.AddDate(0, 0, -90).Unix())
	}
	rec := e.do(http.MethodPatch, "/api/v1/admin/audit/settings", map[string]any{"retentionDays": 30}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	got := decodeJSONBody[auditSettingsJSON](t, rec)
	wantFrom := start.Add(7 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if got.RetentionDays != 30 || got.InForceDays != audit.RetentionDays || got.PendingFrom == nil || *got.PendingFrom != wantFrom {
		t.Errorf("lowered: %+v", got)
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'setting.update' AND details LIKE '%audit_retention_days%'`) != 1 {
		t.Error("the change is not logged")
	}
	e.clock = start.Add(7*24*time.Hour - time.Second)
	e.srv.CleanSessionsOnce(t.Context())
	if old() != 1 {
		t.Error("purged before the 7 days")
	}
	e.clock = start.Add(7 * 24 * time.Hour)
	e.srv.CleanSessionsOnce(t.Context())
	if old() != 0 {
		t.Error("not purged after the 7 days")
	}
	admin = sessionCookieOf(t, e.login("admin", adminPassword, false))
	rec = e.do(http.MethodGet, "/api/v1/admin/audit/settings", nil, withCookie(admin))
	if got = decodeJSONBody[auditSettingsJSON](t, rec); got.InForceDays != 30 || got.PendingFrom != nil {
		t.Errorf("after 7 days: %+v", got)
	}
	// Raised: at once.
	rec = e.do(http.MethodPatch, "/api/v1/admin/audit/settings", map[string]any{"retentionDays": 365}, withCookie(admin))
	if got = decodeJSONBody[auditSettingsJSON](t, rec); got.InForceDays != 365 || got.PendingFrom != nil {
		t.Errorf("raised: %+v", got)
	}
}

// The purge deletes by batches until nothing old is left.
func TestAuditPurgeByBatches(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	n := 2*audit.PurgeBatch + 7
	e.exec(`WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i < ?)
		INSERT INTO audit_log (at, action, details) SELECT ?, 'auth.login_failed', '{"reason":"unknown_name"}' FROM c`,
		n, e.clock.AddDate(0, 0, -400).Unix())
	kept := e.count(`SELECT count(*) FROM audit_log WHERE at >= ?`, e.clock.AddDate(0, 0, -audit.RetentionDays).Unix())
	got, err := audit.Purge(t.Context(), e.srv.q, e.clock, audit.RetentionDays)
	if err != nil || got != int64(n) || e.count(`SELECT count(*) FROM audit_log`) != kept {
		t.Errorf("purged %d of %d (%v), %d left", got, n, err, e.count(`SELECT count(*) FROM audit_log`))
	}
}

// A line written with the context alone (no request: a tus hook, a handler
// that passes ctx) takes the client's address the request left in it.
func TestAuditLineTakesTheAddressOfTheContext(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	ctx := context.WithValue(t.Context(), clientIPKey{}, "192.0.2.77")
	err := e.srv.withTx(ctx, func(q *store.Queries) error {
		return e.srv.audit(ctx, q, nil, audit.Event{Action: audit.SettingSetup})
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'setting.setup' AND ip = '192.0.2.77'`); n < 1 {
		t.Errorf("no line with the context's address: %d", n)
	}
}
