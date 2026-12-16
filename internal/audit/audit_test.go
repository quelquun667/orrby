package audit

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
)

func openDB(t *testing.T) (*sql.DB, *store.Queries) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := db.Migrate(context.Background(), d, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	return d, store.New(d)
}

var at = time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)

func TestCheck(t *testing.T) {
	ok := Event{At: at, Action: GroupRename, Target: Target{Kind: TargetGroup, ID: "3", Label: "HR"},
		Details: map[string]any{"old_name": "RH", "new_name": "HR", "count": 4, "bytes": int64(5 << 30),
			"enabled": true, "percent": nil}}
	if err := Check(ok); err != nil {
		t.Fatalf("a valid event: %v", err)
	}
	type tc struct {
		name string
		edit func(*Event)
		want error
	}
	cases := []tc{
		{"unknown action", func(e *Event) { e.Action = "group.explode" }, ErrUnknownAction},
		{"empty action", func(e *Event) { e.Action = "" }, ErrUnknownAction},
		{"unknown target", func(e *Event) { e.Target.Kind = "planet" }, ErrTargetKind},
		{"no time", func(e *Event) { e.At = time.Time{} }, ErrNoTime},
		{"a long text", func(e *Event) { e.Details = map[string]any{"name": strings.Repeat("é", MaxDetailString+1)} }, ErrDetailValue},
		{"a nested value", func(e *Event) { e.Details = map[string]any{"name": []string{"a"}} }, ErrDetailValue},
		{"bytes", func(e *Event) { e.Details = map[string]any{"name": []byte("a")} }, ErrDetailValue},
		// A value that looks like a token, whatever its key.
		{"a token", func(e *Event) { e.Details = map[string]any{"name": "orrby_" + strings.Repeat("A", 43)} }, ErrSecretDetail},
		{"a token inside a value", func(e *Event) {
			e.Details = map[string]any{"target": "see orrby_" + strings.Repeat("b-_9", 11) + " here"}
		}, ErrSecretDetail},
		// old and new go with a setting, never with a secret one.
		{"old without a setting", func(e *Event) { e.Details = map[string]any{"old": "a"} }, ErrDetailKey},
		{"new without a setting", func(e *Event) { e.Details = map[string]any{"new": "a"} }, ErrDetailKey},
		{"new with an empty setting", func(e *Event) { e.Details = map[string]any{"setting": "", "new": "a"} }, ErrDetailKey},
		{"a known secret setting", func(e *Event) {
			e.Details = map[string]any{"setting": "smtp_pass", "old": "a", "new": "b"}
		}, ErrSecretDetail},
		{"a secret setting by its name", func(e *Event) {
			e.Details = map[string]any{"setting": "mail.Password", "new": "b"}
		}, ErrSecretDetail},
		// A failed sign-in under an unknown name keeps no name.
		{"the typed name as actor", func(e *Event) {
			e.Action, e.Actor, e.Target, e.Details = AuthLoginFailed, Actor{Name: "Hunter2!"}, Target{}, nil
		}, ErrTypedName},
		{"the typed name as target", func(e *Event) {
			e.Action, e.Actor, e.Target, e.Details = AuthLoginFailed, Actor{}, Target{Kind: TargetUser, Label: "Hunter2!"}, nil
		}, ErrTypedName},
		{"the typed name as a bare label", func(e *Event) {
			e.Action, e.Actor, e.Target, e.Details = AuthLoginFailed, Actor{}, Target{Label: "Hunter2!"}, nil
		}, ErrTypedName},
	}
	// Keys out of the list, among them every word the first list refused
	// and those a review found it let through.
	for _, k := range []string{"newPassword", "Token", "s3SecretKey", "password_hash", "recoveryCode",
		"fileContent", "apiKey", "passwd", "pwd", "pass", "passphrase", "pin", "otp", "credentials",
		"authorization", "bearer", "sessionId", "salt", "jwt", "smtp_pass", "mdp", "Name", "NAME", "name "} {
		cases = append(cases, tc{"key " + k, func(e *Event) { e.Details = map[string]any{k: 1} }, ErrDetailKey})
	}
	for _, c := range cases {
		ev := ok
		c.edit(&ev)
		if err := Check(ev); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	for name, ev := range map[string]Event{
		"a string of the longest size": {At: at, Action: UserUpdate,
			Details: map[string]any{"name": strings.Repeat("é", MaxDetailString)}},
		"a plain setting with its values": {At: at, Action: SettingUpdate,
			Details: map[string]any{"setting": "quota_full_mode", "old": "block", "new": "warn"}},
		"a password rule with its values": {At: at, Action: SettingUpdate,
			Details: map[string]any{"setting": "password_accounts_min_length", "old": "10", "new": "12"}},
		"a secret setting by its name only": {At: at, Action: SettingUpdate,
			Details: map[string]any{"setting": "smtp_pass"}},
		"a name that holds orrby_ further on": {At: at, Action: UserUpdate,
			Details: map[string]any{"name": "notes_orrby_2026"}},
		// The prefix alone is no token (owner's decision, 2026-11-25).
		"a group named orrby_team": {At: at, Action: GroupCreate,
			Details: map[string]any{"name": "orrby_team"}},
		"a space named orrby_projets": {At: at, Action: SpaceCreate,
			Details: map[string]any{"name": "orrby_projets"}},
		"a member named orrby_bob": {At: at, Action: GroupMemberAdd,
			Details: map[string]any{"member": "orrby_bob"}},
		"the prefix in capitals": {At: at, Action: UserUpdate,
			Details: map[string]any{"target": "  ORRBY_x"}},
		"a token one character short": {At: at, Action: UserUpdate,
			Details: map[string]any{"name": "orrby_" + strings.Repeat("A", 42)}},
		"an unknown name": {At: at, Action: AuthLoginFailed, IP: "192.0.2.7",
			Details: map[string]any{"reason": ReasonUnknownName}},
		"a known name": {At: at, Action: AuthLoginFailed, Actor: Actor{ID: 3, Name: "alex"},
			Target: Target{Kind: TargetUser, ID: "3", Label: "alex"}},
	} {
		if err := Check(ev); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Each word marks a setting as secret on its own, and the plain settings
// keep their values.
func TestSecretSetting(t *testing.T) {
	for _, w := range secretSettingWords {
		if !SecretSetting("x_" + strings.ToUpper(w) + "_y") {
			t.Errorf("a setting named with %q is not secret", w)
		}
	}
	// Written out, so that a word taken off the list is seen.
	for _, n := range []string{"smtp_pass", "x_pwd", "mdp_x", "x_secret", "api_token", "s3_key", "x_hash",
		"x_cookie", "x_session", "x_cred", "x_auth", "x_bearer", "x_salt", "x_seed", "x_sig", "x_jwt", "x_otp",
		"x_private", "x_code", "orphan_sweep_token_next"} {
		if !SecretSetting(n) {
			t.Errorf("%s is not secret", n)
		}
	}
	for _, n := range secretSettings {
		if !SecretSetting(n) {
			t.Errorf("%s is not secret", n)
		}
	}
	for _, n := range append([]string{"quota_full_mode", "site_name", "audit_retention_days", "audience"}, plainSettings...) {
		if SecretSetting(n) {
			t.Errorf("%s is secret", n)
		}
	}
	if !SecretSetting("s3_secret_key") || !SecretSetting("orphan_sweep_token") {
		t.Error("the known secrets of Orrby")
	}
}

func TestCleanCutsAndEmpties(t *testing.T) {
	// Nobody signed in: no actor, and no name even if the caller gave one
	// (the contract's actor: null).
	p, err := Clean(Event{
		At: at, Actor: Actor{Name: "Hunter2!"}, Action: AuthLogout,
		Target: Target{ID: "x", Label: "y"}, SpaceName: "Compta", IP: "203.0.113.9",
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.ActorID.Valid || p.ActorName != "" || p.SpaceID.Valid || p.TargetID != "" || p.TargetLabel != "" || p.SpaceName != "" {
		t.Errorf("nobody, no target and no space must stay empty: %+v", p)
	}
	named, err := Clean(Event{At: at, Actor: Actor{ID: 5, Name: strings.Repeat("é", 40)}, Action: AuthLogout})
	if err != nil {
		t.Fatal(err)
	}
	if !named.ActorID.Valid || !strings.HasPrefix(strings.Repeat("é", 40), named.ActorName) || len(named.ActorName) != MaxActorName {
		t.Errorf("actor name cut to %d bytes: %q", len(named.ActorName), named.ActorName)
	}
	if p.Details != "{}" || p.At != at.Unix() || p.Ip != "203.0.113.9" {
		t.Errorf("row: %+v", p)
	}
	big := map[string]any{}
	for i := range 40 {
		big[strings.Repeat("a", i+1)] = strings.Repeat("b", 200)
	}
	if _, err := Clean(Event{At: at, Action: UserUpdate, Details: big}); !errors.Is(err, ErrDetailsSize) {
		t.Errorf("details over %d bytes: %v", MaxDetailsJSON, err)
	}
}

func TestRecordWritesInTheCallersTransaction(t *testing.T) {
	ctx := context.Background()
	d, q := openDB(t)
	ev := Event{At: at, Actor: Actor{ID: 7, Name: "alex"}, Action: SpaceQuota,
		Target: Target{Kind: TargetSpace, ID: "4", Label: "Compta"}, SpaceID: 4, SpaceName: "Compta",
		IP: "192.0.2.1", Details: map[string]any{"old_bytes": nil, "new_bytes": int64(50 << 30)}}

	// A rolled back transaction leaves no line.
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := Record(ctx, q.WithTx(tx), ev); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	rows, err := List(ctx, q, Filter{Limit: 10})
	if err != nil || len(rows) != 0 {
		t.Fatalf("after a rollback: %d lines, %v", len(rows), err)
	}

	tx, err = d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := Record(ctx, q.WithTx(tx), ev); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	rows, err = List(ctx, q, Filter{Limit: 10})
	if err != nil || len(rows) != 1 {
		t.Fatalf("after a commit: %d lines, %v", len(rows), err)
	}
	r := rows[0]
	if r.ActorID.Int64 != 7 || r.ActorName != "alex" || r.Action != "space.quota" || r.TargetKind != "space" ||
		r.TargetLabel != "Compta" || r.SpaceID.Int64 != 4 || r.Ip != "192.0.2.1" || r.At != at.Unix() ||
		r.Details != `{"new_bytes":53687091200,"old_bytes":null}` {
		t.Errorf("line: %+v", r)
	}

	// A refused event fails the caller's transaction and writes nothing.
	bad := ev
	bad.Details = map[string]any{"password": "hunter2"}
	if err := Record(ctx, q, bad); !errors.Is(err, ErrDetailKey) {
		t.Errorf("a secret detail: %v", err)
	}
	if n, _ := List(ctx, q, Filter{Limit: 10}); len(n) != 1 {
		t.Errorf("a refused event was written: %d lines", len(n))
	}
}

func TestListFiltersAndPurge(t *testing.T) {
	ctx := context.Background()
	_, q := openDB(t)
	for i, ev := range []Event{
		{At: at.AddDate(0, 0, -200), Actor: Actor{ID: 1, Name: "alex"}, Action: AuthLogin},
		{At: at.AddDate(0, 0, -10), Actor: Actor{ID: 1, Name: "alex"}, Action: AuthLoginFailed},
		{At: at.AddDate(0, 0, -5), Actor: Actor{ID: 2, Name: "sami"}, Action: GroupCreate,
			Target: Target{Kind: TargetGroup, ID: "1", Label: "Compta"}},
		{At: at, Actor: Actor{ID: 2, Name: "sami"}, Action: SpaceRename, SpaceID: 3, SpaceName: "RH",
			Target: Target{Kind: TargetSpace, ID: "3", Label: "RH"}},
	} {
		if err := Record(ctx, q, ev); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
	}
	count := func(f Filter) int {
		t.Helper()
		f.Limit = 100
		rows, err := List(ctx, q, f)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	from, to := at.AddDate(0, 0, -7).Unix(), at.Unix()
	for _, c := range []struct {
		name string
		f    Filter
		want int
	}{
		{"all", Filter{}, 4},
		{"one person", Filter{ActorID: 1}, 2},
		{"one person and an area", Filter{ActorID: 2, Area: "group"}, 1},
		{"one person and a space", Filter{ActorID: 2, SpaceID: 3}, 1},
		{"one person and a period", Filter{ActorID: 1, From: from, To: to}, 0},
		{"one person, a page", Filter{ActorID: 2, Before: 4}, 1},
		{"one area", Filter{Area: AuthLogin.Area()}, 2},
		{"one area and a period", Filter{Area: "auth", From: at.AddDate(0, 0, -30).Unix()}, 1},
		{"one area, a page", Filter{Area: "auth", Before: 2}, 1},
		{"an area that is a prefix of none", Filter{Area: "aut"}, 0},
		{"one space", Filter{SpaceID: 3}, 1},
		{"one space and an area", Filter{SpaceID: 3, Area: "group"}, 0},
		{"one space, a page", Filter{SpaceID: 3, Before: 4}, 0},
		{"a period", Filter{From: from, To: to}, 1},
		{"a page", Filter{Before: 3}, 2},
	} {
		if got := count(c.f); got != c.want {
			t.Errorf("%s: %d lines, want %d", c.name, got, c.want)
		}
	}
	if gone, err := Purge(ctx, q, at, 0); err != nil || gone != 1 {
		t.Errorf("purge at the default retention: %d, %v; want 1", gone, err)
	}
	if gone, err := Purge(ctx, q, at, 30); err != nil || gone != 0 {
		t.Errorf("purge at 30 days: %d, %v; want 0", gone, err)
	}
	if gone, err := Purge(ctx, q, at, MinRetentionDays-1); err != nil || gone != 0 {
		t.Errorf("a retention under the minimum reads as the default: %d, %v", gone, err)
	}
}

// The web contract's AuditAction and AuditTargetKind list the same values
// as this package.
func TestActionsMatchTheWebContract(t *testing.T) {
	var actions []string
	for _, a := range Actions {
		actions = append(actions, string(a))
	}
	if got := webUnion(t, "AuditAction"); !slices.Equal(got, actions) {
		t.Errorf("AuditAction in types.ts:\n%v\nwant\n%v", got, actions)
	}
	var kinds []string
	for _, k := range targetKinds {
		if k != TargetNone {
			kinds = append(kinds, string(k))
		}
	}
	if got := webUnion(t, "AuditTargetKind"); !slices.Equal(got, kinds) {
		t.Errorf("AuditTargetKind in types.ts:\n%v\nwant\n%v", got, kinds)
	}
}

// The web contract's AuditArea lists the areas of Actions, and its
// AuditDetailKey the keys of DetailKeys.
func TestDetailKeysMatchTheWebContract(t *testing.T) {
	var areas []string
	for _, a := range Actions {
		if !slices.Contains(areas, a.Area()) {
			areas = append(areas, a.Area())
		}
	}
	if got := webUnion(t, "AuditArea"); !slices.Equal(got, areas) {
		t.Errorf("AuditArea in types.ts:\n%v\nwant\n%v", got, areas)
	}
	if got := webUnion(t, "AuditDetailKey"); !slices.Equal(got, DetailKeys) {
		t.Errorf("AuditDetailKey in types.ts:\n%v\nwant\n%v", got, DetailKeys)
	}
}

// planDB is a store.DBTX that keeps the query plan of every query it runs.
type planDB struct {
	*sql.DB
	t     *testing.T
	plans []string
}

func (p *planDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	rows, err := p.DB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		p.t.Fatalf("explain: %v", err)
	}
	var steps []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			p.t.Fatal(err)
		}
		steps = append(steps, detail)
	}
	_ = rows.Close()
	p.plans = append(p.plans, strings.Join(steps, "; "))
	return p.DB.QueryContext(ctx, query, args...)
}

// Every page of the Journal, first or deep, with any filter, is a search
// by an index ending with the id, never a scan of the log nor a sort
// (before the fix: "SCAN audit_log" for every filter).
func TestListUsesAnIndex(t *testing.T) {
	ctx := context.Background()
	d, _ := openDB(t)
	p := &planDB{DB: d, t: t}
	q := store.New(p)
	for _, c := range []struct {
		f     Filter
		query Query
		plan  string
	}{
		{Filter{}, QueryAll, "SEARCH audit_log USING INTEGER PRIMARY KEY (rowid<?)"},
		{Filter{Before: 5000, From: 1, To: 2}, QueryAll, "SEARCH audit_log USING INTEGER PRIMARY KEY (rowid<?)"},
		{Filter{ActorID: 3, Before: 5000}, QueryOfActor, "SEARCH audit_log USING INDEX audit_log_actor (actor_id=? AND id<?)"},
		{Filter{ActorID: 3, SpaceID: 2, Area: "auth"}, QueryOfActor, "SEARCH audit_log USING INDEX audit_log_actor (actor_id=? AND id<?)"},
		{Filter{SpaceID: 3, Before: 5000}, QueryOfSpace, "SEARCH audit_log USING INDEX audit_log_space (space_id=? AND id<?)"},
		{Filter{SpaceID: 3, Area: "node", From: 1}, QueryOfSpace, "SEARCH audit_log USING INDEX audit_log_space (space_id=? AND id<?)"},
		{Filter{Area: "auth", Before: 5000}, QueryOfArea, "SEARCH audit_log USING INDEX audit_log_area (area=? AND id<?)"},
		{Filter{Area: "group", To: 9}, QueryOfArea, "SEARCH audit_log USING INDEX audit_log_area (area=? AND id<?)"},
	} {
		if got := PickQuery(c.f); got != c.query {
			t.Errorf("%+v: query %d, want %d", c.f, got, c.query)
		}
		p.plans = nil
		c.f.Limit = 50
		if _, err := List(ctx, q, c.f); err != nil {
			t.Fatal(err)
		}
		if len(p.plans) != 1 || p.plans[0] != c.plan {
			t.Errorf("%+v: plan %q, want %q", c.f, p.plans, c.plan)
		}
	}
}

// webUnion gives the values of the union type name of the web contract.
func webUnion(t *testing.T, name string) []string {
	t.Helper()
	src, err := os.ReadFile("../../web/src/lib/api/types.ts")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)export type ` + name + ` =(.*?);`).FindSubmatch(src)
	if m == nil {
		t.Fatalf("no type %s in types.ts", name)
	}
	var out []string
	for _, v := range regexp.MustCompile(`'([^']*)'`).FindAllSubmatch(m[1], -1) {
		out = append(out, string(v[1]))
	}
	return out
}

// A lowered retention waits RetentionDelay; a raised one is in force at
// once; asked again, a waiting lowering keeps its day.
func TestRetentionChange(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	r := Retention{Days: 180}.Change(30, now)
	if r.InForce(now) != 180 || r.InForce(now.Add(RetentionDelay-time.Second)) != 180 || r.InForce(now.Add(RetentionDelay)) != 30 {
		t.Errorf("lowered: %+v", r)
	}
	if !r.Pending(now).Equal(now.Add(RetentionDelay)) || !r.Pending(now.Add(RetentionDelay)).IsZero() {
		t.Errorf("pending: %v", r.Pending(now))
	}
	if again := r.Change(30, now.Add(time.Hour)); again != r {
		t.Errorf("asked again: %+v", again)
	}
	// Lowered again while waiting: the one in force stays, from the new day.
	later := now.Add(24 * time.Hour)
	if r2 := r.Change(60, later); r2.InForce(later.Add(RetentionDelay-time.Second)) != 180 || r2.InForce(later.Add(RetentionDelay)) != 60 {
		t.Errorf("lowered again: %+v", r2)
	}
	// Raised, even while a lowering waits: at once.
	for _, from := range []Retention{{Days: 30}, r} {
		if up := from.Change(365, later); up.InForce(later) != 365 || !up.Pending(later).IsZero() {
			t.Errorf("raised from %+v: %+v", from, up)
		}
	}
	if same := (Retention{Days: 180}).Change(200, now); same.InForce(now) != 200 {
		t.Errorf("raised: %+v", same)
	}
}

// TestCheckEntraActions: each action of Entra ID passes Check with its
// details, in the area "directory".
func TestCheckEntraActions(t *testing.T) {
	for _, ev := range []Event{
		{At: at, Action: DirectoryEntraTested, Details: map[string]any{"target": "global", "reason": "ok"}},
		{At: at, Action: DirectoryEntraSecretSet, Details: map[string]any{"target": "global"}},
		{At: at, Action: DirectoryEntraSecretCleared, Details: map[string]any{"reason": "settings_changed"}},
		{At: at, Action: DirectoryEntraSecretExpiring, Details: map[string]any{"target": "2027-06-30", "reason": "soon"}},
		{At: at, Action: DirectorySSOLinkedAuto, Target: Target{Kind: TargetUser, ID: "7", Label: "alex"},
			Details: map[string]any{"name": "alex", "issuer": "https://login.microsoftonline.com/t/v2.0"}},
		{At: at, Action: DirectorySSORelinkedAuto, Target: Target{Kind: TargetUser, ID: "7", Label: "alex"},
			Details: map[string]any{"old_name": "alex", "name": "alex.martin", "issuer": "https://login.microsoftonline.com/t/v2.0"}},
	} {
		if err := Check(ev); err != nil {
			t.Errorf("%s: %v", ev.Action, err)
		}
		if ev.Action.Area() != "directory" {
			t.Errorf("%s: area %q", ev.Action, ev.Action.Area())
		}
	}
}
