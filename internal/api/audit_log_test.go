package api

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
)

// auditPage reads GET /admin/audit?query as admin.
func (e *testEnv) auditPage(admin *http.Cookie, query string) (events []auditEventJSON, next *int64) {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/admin/audit?"+query, nil, withCookie(admin))
	wantStatus(e.t, rec, http.StatusOK)
	var got struct {
		Events     []auditEventJSON `json:"events"`
		NextBefore *int64           `json:"nextBefore"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		e.t.Fatal(err)
	}
	return got.Events, got.NextBefore
}

func actionsOf(events []auditEventJSON) []string {
	out := make([]string, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.Action)
	}
	return out
}

// The log is for administrators only: never anonymous, never a person,
// never an API token (even an administrator's own).
func TestAuditRoutesAreForAdministrators(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))
	adminToken := e.newToken(admin, "read")
	for _, path := range []string{"/api/v1/admin/audit", "/api/v1/admin/audit.csv", "/api/v1/admin/audit/settings"} {
		wantError(t, e.do(http.MethodGet, path, nil), http.StatusUnauthorized, "unauthenticated")
		wantError(t, e.do(http.MethodGet, path, nil, withCookie(alex)), http.StatusForbidden, "forbidden")
		if rec := e.do(http.MethodGet, path, nil, bearer(adminToken.Secret)); rec.Code == http.StatusOK {
			t.Errorf("GET %s with an administrator's token = 200", path)
		}
		wantStatus(t, e.do(http.MethodGet, path, nil, withCookie(admin)), http.StatusOK)
	}
	wantError(t, e.do(http.MethodPatch, "/api/v1/admin/audit/settings", map[string]any{"retentionDays": 30},
		withCookie(alex)), http.StatusForbidden, "forbidden")
	if rec := e.do(http.MethodPatch, "/api/v1/admin/audit/settings", map[string]any{"retentionDays": 30},
		bearer(adminToken.Secret)); rec.Code == http.StatusOK {
		t.Error("PATCH /admin/audit/settings with a token = 200")
	}
}

// The actions write their lines, with the actor, the target and the
// details the Journal reads; a failed sign-in under an unknown name keeps
// nothing typed, and no line holds a password or a token.
func TestAuditEventsOfTheActions(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	wantStatus(t, e.login("alex", "wrong-password-1", false), http.StatusUnauthorized)
	const typedName = "orrby_mistyped-secret"
	wantStatus(t, e.login(typedName, "whatever-123", false), http.StatusUnauthorized)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))
	tok := e.newToken(alex, "read")
	wantStatus(t, e.do(http.MethodDelete, "/api/v1/account/tokens/"+strconv.FormatInt(tok.Token.ID, 10), nil, withCookie(alex)),
		http.StatusNoContent)
	rec := e.do(http.MethodPost, "/api/v1/admin/groups", map[string]any{"name": "RH", "memberIds": []int64{alexID}},
		withCookie(admin))
	wantStatus(t, rec, http.StatusCreated)
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"isAdmin": true}, withCookie(admin)), http.StatusOK)
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules",
		map[string]any{"accounts": rule(12, false, false, false, false)}, withCookie(admin)), http.StatusOK)

	events, _ := e.auditPage(admin, "")
	want := []string{"setting.setup", "user.create", "auth.login_failed", "auth.login_failed", "auth.login",
		"token.create", "token.revoke", "group.create", "group.member_add", "user.update", "setting.update"}
	got := actionsOf(events)
	slices.Reverse(got)
	for _, a := range want {
		i := slices.Index(got, a)
		if i < 0 {
			t.Fatalf("no %s in %v", a, got)
		}
		got = got[i+1:]
	}

	byAction := map[string][]auditEventJSON{}
	for _, ev := range events {
		byAction[ev.Action] = append(byAction[ev.Action], ev)
	}
	failed := byAction["auth.login_failed"]
	if len(failed) != 2 {
		t.Fatalf("failed sign-ins = %d, want 2", len(failed))
	}
	// Newest first: the unknown name, then alex's wrong password.
	if failed[0].Actor != nil || failed[0].Target != nil || !strings.Contains(string(failed[0].Details), audit.ReasonUnknownName) {
		t.Errorf("unknown name = %+v %s", failed[0], failed[0].Details)
	}
	if failed[1].Actor == nil || failed[1].Actor.Name != "alex" || !strings.Contains(string(failed[1].Details), "wrong_password") {
		t.Errorf("wrong password = %+v %s", failed[1], failed[1].Details)
	}
	if ev := byAction["group.member_add"][0]; ev.Target == nil || ev.Target.Label != "RH" || string(ev.Details) != `{"member":"alex"}` {
		t.Errorf("member add = %+v %s", ev.Target, ev.Details)
	}
	if ev := byAction["user.update"][0]; string(ev.Details) != `{"new":"admin","old":"user","setting":"role"}` {
		t.Errorf("user.update = %s", ev.Details)
	}
	if ev := byAction["auth.login"][0]; ev.Actor == nil || ev.Actor.ID != alexID || ev.IP == "" {
		t.Errorf("auth.login = %+v", ev)
	}

	// Nothing secret anywhere in the table.
	var dump string
	if err := e.db.QueryRowContext(t.Context(), `SELECT group_concat(actor_name || target_label || space_name || details, '|') FROM audit_log`).
		Scan(&dump); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{typedName, "orrby_", userPassword, "wrong-password-1", "whatever-123", tok.Secret} {
		if strings.Contains(dump, secret) {
			t.Errorf("the log holds %q", secret)
		}
	}
}

// A line that cannot be written fails the action: the change and its line
// go together.
func TestAuditWriteFailureFailsTheAction(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.exec(`CREATE TRIGGER audit_refuse BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/groups", map[string]any{"name": "RH"}, withCookie(admin)),
		http.StatusInternalServerError)
	if n := e.count(`SELECT count(*) FROM groups WHERE name = 'RH'`); n != 0 {
		t.Errorf("groups = %d after a failed line, want 0", n)
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/users",
		map[string]any{"username": "sam", "password": userPassword, "isAdmin": false}, withCookie(admin)),
		http.StatusInternalServerError)
	if n := e.count(`SELECT count(*) FROM users WHERE username = 'sam'`); n != 0 {
		t.Errorf("users = %d after a failed line, want 0", n)
	}
}

func TestAuditFiltersPagesAndExport(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	for i := range 105 {
		e.exec(`INSERT INTO audit_log (at, action, details) VALUES (?, 'setting.update', '{"setting":"=cmd|calc"}')`,
			e.clock.Unix()-int64(i))
	}
	first, next := e.auditPage(admin, "area=setting")
	if len(first) != auditPageSize || next == nil {
		t.Fatalf("first page = %d, next %v", len(first), next)
	}
	rest, end := e.auditPage(admin, "area=setting&before="+strconv.FormatInt(*next, 10))
	if len(rest) != 6 || end != nil { // 105 lines + the setup's setting.setup
		t.Errorf("second page = %d, next %v", len(rest), end)
	}
	if evs, _ := e.auditPage(admin, "area=group"); len(evs) != 0 {
		t.Errorf("area=group = %d lines", len(evs))
	}
	for _, q := range []string{"area=nope", "actor=x", "actor=-1", "space=0", "from=yesterday", "before=x",
		"from=2026-11-20&to=2026-11-19"} {
		wantError(t, e.do(http.MethodGet, "/api/v1/admin/audit?"+q, nil, withCookie(admin)), http.StatusUnprocessableEntity, "validation")
	}

	rec := e.do(http.MethodGet, "/api/v1/admin/audit.csv?area=setting", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Errorf("Content-Type = %q", ct)
	}
	rows, err := csv.NewReader(rec.Body).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 107 || !slices.Equal(rows[0], auditCSVHeader) {
		t.Fatalf("export = %d rows, header %v", len(rows), rows[0])
	}
	for _, row := range rows[1:] {
		for _, f := range row {
			if f != "" && strings.ContainsRune("=+-@", rune(f[0])) {
				t.Fatalf("a field starts a formula: %q", f)
			}
		}
	}
}

func TestCSVSafe(t *testing.T) {
	for in, want := range map[string]string{"=1+1": "'=1+1", "+1": "'+1", "-1": "'-1", "@SUM(A1)": "'@SUM(A1)",
		"\tx": "'\tx", "\rx": "'\rx", "alex": "alex", "": "", "1=1": "1=1"} {
		if got := csvSafe(in); got != want {
			t.Errorf("csvSafe(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAuditRetention(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	rec := e.do(http.MethodGet, "/api/v1/admin/audit/settings", nil, withCookie(admin))
	if got := strings.TrimSpace(rec.Body.String()); got != `{"retentionDays":180,"inForceDays":180,"pendingFrom":null}` {
		t.Errorf("default = %s", got)
	}
	for _, bad := range []any{29, 3651, "60", 60.5, nil} {
		wantError(t, e.do(http.MethodPatch, "/api/v1/admin/audit/settings", map[string]any{"retentionDays": bad},
			withCookie(admin)), http.StatusUnprocessableEntity, "validation")
	}
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/audit/settings", map[string]any{"retentionDays": 30},
		withCookie(admin)), http.StatusOK)
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'setting.update'
		AND details = '{"new":"30","old":null,"setting":"audit_retention_days"}'`); n != 1 {
		t.Errorf("retention lines = %d, want 1", n)
	}
	// A lowering takes effect 7 days later (owner's decision, 2026-11-25).
	e.clock = e.clock.Add(audit.RetentionDelay)
	day := int64(24 * 60 * 60)
	e.exec(`INSERT INTO audit_log (at, action) VALUES (?, 'auth.logout')`, e.clock.Unix()-31*day)
	e.exec(`INSERT INTO audit_log (at, action) VALUES (?, 'auth.logout')`, e.clock.Unix()-29*day)
	e.srv.CleanSessionsOnce(t.Context())
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'auth.logout'`); n != 1 {
		t.Errorf("after the purge, %d old lines, want 1 (the one of 29 days)", n)
	}
}

// ---- The pure decisions ----

func TestLoginFailedEvent(t *testing.T) {
	ev := loginFailedEvent(store.User{}, false, "wrong_password")
	if ev.Actor != (audit.Actor{}) || ev.Target != (audit.Target{}) || ev.Details["reason"] != audit.ReasonUnknownName {
		t.Errorf("unknown name = %+v", ev)
	}
	if err := audit.Check(withTime(ev)); err != nil {
		t.Errorf("unknown name: %v", err)
	}
	u := store.User{ID: 4, Username: "alex", Disabled: true}
	if r := loginFailedReason(u, true); r != "disabled" {
		t.Errorf("reason = %s", r)
	}
	if ev := loginFailedEvent(u, true, "wrong_code"); ev.Actor.ID != 4 || ev.Details["reason"] != "wrong_code" {
		t.Errorf("known name = %+v", ev)
	}
}

func TestSettingEventKeepsNoSecret(t *testing.T) {
	ev := settingEvent("smtp_pass", "old-secret", true, "new-secret", true)
	if _, ok := ev.Details["new"]; ok || ev.Details["setting"] != "smtp_pass" {
		t.Errorf("secret setting = %v", ev.Details)
	}
	ev = settingEvent("quota_default_bytes", "", false, strings.Repeat("9", 400), true)
	if err := audit.Check(withTime(ev)); err != nil {
		t.Errorf("long value: %v", err)
	}
	if ev.Details["old"] != nil {
		t.Errorf("old of an unset setting = %v", ev.Details["old"])
	}
}

func TestUserChangeEvents(t *testing.T) {
	before := userAudit{user: store.User{ID: 2, Username: "alex"}, groups: map[int64]string{1: "RH", 2: "Ventes"}}
	after := userAudit{user: store.User{ID: 2, Username: "alex", Disabled: true, IsAdmin: true,
		PasswordHash: sql.NullString{String: "h", Valid: true}, QuotaBytes: sql.NullInt64{Int64: 10, Valid: true}},
		groups: map[int64]string{2: "Ventes", 3: "Paie"}}
	var got []string
	for _, ev := range userChangeEvents(before, after, true) {
		if err := audit.Check(withTime(ev)); err != nil {
			t.Errorf("%s: %v", ev.Action, err)
		}
		got = append(got, string(ev.Action)+":"+ev.Target.Label)
	}
	want := []string{"user.disable:alex", "user.update:alex", "user.password_reset:alex", "auth.two_factor_off:alex",
		"user.quota:alex", "group.member_add:Paie", "group.member_remove:RH"}
	if !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
	if evs := userChangeEvents(before, before, false); len(evs) != 0 {
		t.Errorf("no change = %d events", len(evs))
	}
}

func TestACLChanges(t *testing.T) {
	pn := principalNames{users: map[int64]string{5: "sam"}, groups: map[int64]string{1: "RH", 2: "Ventes"}}
	before := map[aclKey]string{{group: true, id: 1}: "read", {id: 5}: "write"}
	after := entryLevels([]access.Entry{{Type: access.Group, ID: 1, Level: access.Write}, {Type: access.Group, ID: 2, Level: access.Read}})
	got, _ := json.Marshal(aclChanges(before, after, pn))
	want := `[{"group":"RH","new_level":"write","old_level":"read"},{"group":"Ventes","new_level":"read"},` +
		`{"member":"sam","new_level":null,"old_level":"write"}]`
	if string(got) != want {
		t.Errorf("changes = %s\nwant      %s", got, want)
	}
	n := store.Node{ID: "n1", Name: "Paie", InheritAcl: true}
	evs := nodeAccessEvents(n, store.Space{ID: 3, Name: "Équipe"}, before, before, false, false, pn)
	if len(evs) != 1 || evs[0].Details["kind"] != "inherit" || evs[0].Details["enabled"] != false || evs[0].SpaceID != 3 {
		t.Errorf("inherit cut = %+v", evs)
	}
}

func TestGroupChangeEvents(t *testing.T) {
	created := groupAudit{group: store.Group{ID: 7, Name: "RH"}, members: map[int64]string{2: "alex"}}
	var got []string
	for _, ev := range groupChangeEvents(groupAudit{}, created) {
		got = append(got, string(ev.Action))
	}
	if !slices.Equal(got, []string{"group.create", "group.member_add"}) {
		t.Errorf("created = %v", got)
	}
	renamed := groupAudit{group: store.Group{ID: 7, Name: "RH2"}, members: map[int64]string{}}
	evs := groupChangeEvents(created, renamed)
	if len(evs) != 2 || evs[0].Details["old_name"] != "RH" || evs[1].Action != audit.GroupMemberRemove {
		t.Errorf("renamed = %+v", evs)
	}
}

func TestParseAuditFilter(t *testing.T) {
	f, fields := parseAuditFilter(url.Values{"actor": {"3"}, "area": {"auth"}, "from": {"2026-11-01"},
		"to": {"2026-11-25T10:00:00Z"}, "before": {"40"}})
	if len(fields) != 0 || f.ActorID != 3 || f.Area != "auth" || f.Before != 40 || f.From != 1793491200 || f.To == 0 {
		t.Errorf("filter = %+v %v", f, fields)
	}
	if !slices.Contains(auditAreas(), "upload") {
		t.Error("the areas miss upload")
	}
}

func TestRefusedReason(t *testing.T) {
	if refusedReason(errQuotaExceeded) != refusedQuota || refusedReason(errFileTypeBlocked) != refusedFileType ||
		refusedReason(errTooManyUploads) != "" || refusedReason(sql.ErrNoRows) != "" {
		t.Error("refusedReason")
	}
}

func withTime(ev audit.Event) audit.Event {
	ev.At = time.Unix(1_800_000_000, 0)
	return ev
}

// The Quotas page counts the uploads refused these 30 days.
func TestRefusedUploadsAreCounted(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.srv.noteRefusedUpload(t.Context(), store.User{ID: 1, Username: "admin"}, store.Space{}, "a.exe", 10, errFileTypeBlocked)
	e.srv.noteRefusedUpload(t.Context(), store.User{ID: 1, Username: "admin"}, store.Space{}, "b.exe", 10, errFileTypeBlocked)
	e.srv.noteRefusedUpload(t.Context(), store.User{ID: 1, Username: "admin"}, store.Space{}, "big.iso", 10, errQuotaExceeded)
	e.srv.noteRefusedUpload(t.Context(), store.User{ID: 1, Username: "admin"}, store.Space{}, "c.txt", 10, errTooManyUploads)
	e.exec(`INSERT INTO audit_log (at, action, details) VALUES (?, 'upload.refused', '{"reason":"file_type"}')`,
		e.clock.AddDate(0, 0, -31).Unix())
	rec := e.do(http.MethodGet, "/api/v1/admin/file-types", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"refused30d":2`) {
		t.Errorf("file types = %s", rec.Body.String())
	}
	q, ft, err := e.srv.refusedUploads30d(t.Context())
	if err != nil || q != 1 || ft != 2 {
		t.Errorf("refused = %d, %d, %v", q, ft, err)
	}
}
