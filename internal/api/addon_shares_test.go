package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addonshare"
	"github.com/quelquun667/orrby/internal/db/store"
)

// sharesEnv is a server with alex (the owner), sam, kim, lou (turned off)
// and max, the groups Compta (sam, kim) and Club (max, alex).
type sharesEnv struct {
	*testEnv
	admin                      *http.Cookie
	adminID                    int64
	alex, sam, kim, lou, maxID int64
}

func newSharesEnv(t *testing.T) *sharesEnv {
	t.Helper()
	e := &sharesEnv{testEnv: newEnv(t)}
	e.admin = e.setupAdmin()
	if err := e.db.QueryRowContext(t.Context(), `SELECT id FROM users WHERE username = 'admin'`).Scan(&e.adminID); err != nil {
		t.Fatal(err)
	}
	e.alex = e.createUser(e.admin, "alex", false)
	e.sam = e.createUser(e.admin, "sam", false)
	e.kim = e.createUser(e.admin, "kim", false)
	e.lou = e.createUser(e.admin, "lou", false)
	e.maxID = e.createUser(e.admin, "max", false)
	e.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, e.lou)
	e.exec(`INSERT INTO groups (id, name) VALUES (7, 'Compta'), (8, 'Club')`)
	e.exec(`INSERT INTO group_members (group_id, user_id) VALUES (7, ?), (7, ?), (8, ?), (8, ?)`, e.sam, e.kim, e.maxID, e.alex)
	return e
}

func (e *sharesEnv) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.db.ExecContext(e.t.Context(), q, args...); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

// set runs ShareSet in a transaction it commits, or rolls back when rollback
// is set.
func (e *sharesEnv) set(ctx context.Context, addonID string, by, owner int64, object string, rollback bool, entries ...addonshare.Entry) ([]addon.ShareView, error) {
	e.t.Helper()
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	got, err := e.srv.ShareSet(ctx, tx, addonID, by, owner, object, entries)
	if err != nil || rollback {
		_ = tx.Rollback()
		return got, err
	}
	if err := tx.Commit(); err != nil {
		e.t.Fatal(err)
	}
	return got, nil
}

// lines are the share.* lines of the journal: action, actor, ip, details.
func (e *sharesEnv) lines() []string {
	e.t.Helper()
	rows, err := e.db.QueryContext(e.t.Context(), `SELECT action || ' ' || coalesce(actor_name, '') || ' ' || ip || ' ' || target_id || ' ' || details
		FROM audit_log WHERE action LIKE 'share.%' ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func (e *sharesEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRowContext(e.t.Context(), q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func shareViewsText(v []addon.ShareView) string {
	var out []string
	for _, s := range v {
		x := fmt.Sprintf("%s:%s:%d", s.Kind, s.Name, s.Level)
		if s.Disabled {
			x += ":off"
		}
		if s.DirectoryMissing {
			x += ":missing"
		}
		out = append(out, x)
	}
	return strings.Join(out, " ")
}

func shareUser(id int64, l addonshare.Level) addonshare.Entry {
	return addonshare.Entry{Kind: addonshare.KindUser, ID: id, Level: l}
}

func shareGroup(id int64, l addonshare.Level) addonshare.Entry {
	return addonshare.Entry{Kind: addonshare.KindGroup, ID: id, Level: l}
}

// TestShares is the core behind Host.Shares (1.9.0): Set and its refusals
// and journal, Of, Reach, SharedWith, LevelOf and LevelsOf under the rule of
// the component (#78), and ForgetIn.
func TestShares(t *testing.T) {
	e := newSharesEnv(t)
	ctx := context.WithValue(t.Context(), clientIPKey{}, "192.0.2.4")
	read, edit := addonshare.Read, addonshare.Edit

	// Refusals: nothing written, nothing in the journal.
	refusals := []struct {
		name    string
		entries []addonshare.Entry
		want    error
		field   string
	}{
		{"too many", func() []addonshare.Entry {
			var out []addonshare.Entry
			for i := range 201 {
				out = append(out, shareGroup(int64(1000+i), read))
			}
			return out
		}(), addon.ErrShareTooMany, ""},
		{"the owner names itself", []addonshare.Entry{shareUser(e.alex, read)}, addonshare.ErrSelf, ""},
		{"invalid level", []addonshare.Entry{shareUser(e.sam, addonshare.Owner)}, addon.ErrShareInvalid, ""},
		{"invalid kind", []addonshare.Entry{{Kind: "role", ID: e.sam, Level: read}}, addon.ErrShareInvalid, ""},
		{"unknown account", []addonshare.Entry{shareUser(9999, read)}, addon.ErrShareUnknown, "users"},
		{"unknown group", []addonshare.Entry{shareUser(e.sam, read), shareGroup(99, read)}, addon.ErrShareUnknown, "groups"},
		{"turned-off account, new", []addonshare.Entry{shareUser(e.lou, read)}, addon.ErrShareUnknown, "users"},
	}
	for _, c := range refusals {
		_, err := e.set(ctx, "calendar", e.alex, e.alex, "100", false, c.entries...)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
		var u *addon.ShareUnknown
		if c.field != "" && (!errors.As(err, &u) || u.Field != c.field) {
			t.Errorf("%s: %v, want the field %s", c.name, err, c.field)
		}
	}
	if errors.Is(shareSelfErr(e, ctx), addon.ErrShareInvalid) == false {
		t.Error("ErrSelf does not wrap ErrShareInvalid")
	}
	if n := e.count(`SELECT count(*) FROM addon_shares`); n != 0 {
		t.Fatalf("%d rows after the refusals", n)
	}

	// A first share: groups first, then accounts; one journal line per
	// entry, its actor the account by (no session in ctx), its address
	// from ctx, the object by its id.
	got, err := e.set(ctx, "calendar", e.alex, e.alex, "100", false, shareUser(e.sam, read), shareGroup(7, edit), shareUser(e.sam, read))
	if err != nil || shareViewsText(got) != "group:Compta:2 user:sam:1" {
		t.Fatalf("Set = %s, %v", shareViewsText(got), err)
	}
	want := []string{
		`share.update alex 192.0.2.4 calendar {"group":"Compta","kind":"group","new":"edit","old":null,"target":"100"}`,
		`share.update alex 192.0.2.4 calendar {"kind":"user","member":"sam","new":"read","old":null,"target":"100"}`,
	}
	if l := e.lines(); !slices.Equal(l, want) {
		t.Fatalf("journal\n%s\nwant\n%s", strings.Join(l, "\n"), strings.Join(want, "\n"))
	}
	// The same share in another order: nothing written.
	if got, err := e.set(ctx, "calendar", e.alex, e.alex, "100", false, shareGroup(7, edit), shareUser(e.sam, read)); err != nil || shareViewsText(got) != "group:Compta:2 user:sam:1" {
		t.Fatalf("Set again = %s, %v", shareViewsText(got), err)
	}
	if l := e.lines(); len(l) != 2 {
		t.Fatalf("an unchanged Set wrote %d lines", len(l)-2)
	}
	// Another owner's rows for the object: refused.
	if _, err := e.set(ctx, "calendar", e.sam, e.sam, "100", false, shareUser(e.kim, read)); !errors.Is(err, addon.ErrShareOwner) {
		t.Errorf("rows of another owner: %v, want ErrShareOwner", err)
	}
	// In a transaction rolled back: nothing stays, neither row nor line.
	if _, err := e.set(ctx, "calendar", e.alex, e.alex, "100", true, shareUser(e.kim, edit)); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.srv.ShareOf(ctx, "calendar", "100"); shareViewsText(v) != "group:Compta:2 user:sam:1" || len(e.lines()) != 2 {
		t.Errorf("after a rollback: %s, %d lines", shareViewsText(v), len(e.lines()))
	}

	// lou turned off after being shared with: kept, shown as such; a Set
	// that keeps lou passes, one that adds lou again once removed does not.
	e.exec(`UPDATE users SET disabled = 0 WHERE id = ?`, e.lou)
	if _, err := e.set(ctx, "calendar", e.alex, e.alex, "100", false, shareGroup(7, edit), shareUser(e.sam, read), shareUser(e.lou, read)); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, e.lou)
	got, err = e.set(ctx, "calendar", e.alex, e.alex, "100", false, shareGroup(7, read), shareUser(e.sam, read), shareUser(e.lou, edit))
	if err != nil || shareViewsText(got) != "group:Compta:1 user:lou:2:off user:sam:1" {
		t.Fatalf("keeping a turned-off account: %s, %v", shareViewsText(got), err)
	}
	if _, err := e.set(ctx, "calendar", e.alex, e.alex, "101", false, shareUser(e.lou, read)); !errors.Is(err, addon.ErrShareUnknown) {
		t.Errorf("a turned-off account on another object: %v", err)
	}
	want = append(want,
		`share.update alex 192.0.2.4 calendar {"kind":"user","member":"lou","new":"read","old":null,"target":"100"}`,
		`share.update alex 192.0.2.4 calendar {"group":"Compta","kind":"group","new":"read","old":"edit","target":"100"}`,
		`share.update alex 192.0.2.4 calendar {"kind":"user","member":"lou","new":"edit","old":"read","target":"100"}`,
	)
	if l := e.lines(); !slices.Equal(l, want) {
		t.Fatalf("journal\n%s\nwant\n%s", strings.Join(l, "\n"), strings.Join(want, "\n"))
	}

	// Reach: Compta (sam, kim), sam, lou (off): 2. With Club, alex (the
	// owner, in Club) is left out: max only adds 1.
	if n, err := e.srv.ShareReach(ctx, e.adminID, e.alex, []addonshare.Entry{shareGroup(7, read), shareUser(e.sam, read), shareUser(e.lou, edit)}); err != nil || n != 2 {
		t.Errorf("Reach = %d, %v; want 2", n, err)
	}
	if n, err := e.srv.ShareReach(ctx, e.adminID, e.alex, []addonshare.Entry{shareGroup(7, read), shareGroup(8, read)}); err != nil || n != 3 {
		t.Errorf("Reach with the owner's group = %d, %v; want 3", n, err)
	}
	if n, err := e.srv.ShareReach(ctx, e.adminID, e.alex, nil); err != nil || n != 0 {
		t.Errorf("Reach of nothing = %d, %v", n, err)
	}

	// S9, kept by the core: anyone but an active administrator is refused,
	// a disabled administrator and a request made with the administrator's
	// own token too.
	e.exec(`UPDATE users SET is_admin = 1 WHERE id = ?`, e.maxID)
	reachEntries := []addonshare.Entry{shareGroup(7, read)}
	tokenCtx := context.WithValue(ctx, sessionKey{}, &session{user: store.User{ID: e.adminID}, apiToken: true})
	for name, by := range map[string]int64{"a plain account": e.alex, "an unknown account": 99999} {
		if n, err := e.srv.ShareReach(ctx, by, e.alex, reachEntries); !errors.Is(err, addon.ErrShareNotAdmin) || n != 0 {
			t.Errorf("Reach by %s = %d, %v; want ErrShareNotAdmin", name, n, err)
		}
	}
	if n, err := e.srv.ShareReach(tokenCtx, e.adminID, e.alex, reachEntries); !errors.Is(err, addon.ErrShareNotAdmin) || n != 0 {
		t.Errorf("Reach by the administrator's token = %d, %v; want ErrShareNotAdmin", n, err)
	}
	e.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, e.maxID)
	if _, err := e.srv.ShareReach(ctx, e.maxID, e.alex, reachEntries); !errors.Is(err, addon.ErrShareNotAdmin) {
		t.Errorf("Reach by a disabled administrator: %v; want ErrShareNotAdmin", err)
	}
	e.exec(`UPDATE users SET is_admin = 0, disabled = 0 WHERE id = ?`, e.maxID)

	// LevelOf and SharedWith: kim through Compta (read), sam read, alex
	// owner, max nothing.
	for _, c := range []struct {
		person int64
		want   addonshare.Level
	}{{e.alex, addonshare.Owner}, {e.sam, read}, {e.kim, read}, {e.maxID, addonshare.None}, {e.lou, edit}, {e.adminID, addonshare.None}} {
		if l, err := e.srv.ShareLevelOf(ctx, "calendar", c.person, e.alex, "100"); err != nil || l != c.want {
			t.Errorf("LevelOf(%d) = %d, %v; want %d", c.person, l, err, c.want)
		}
	}
	if l, err := e.srv.ShareLevelOf(ctx, "reminders", e.sam, e.alex, "100"); err != nil || l != addonshare.None {
		t.Errorf("another component's object: %d, %v", l, err)
	}
	levels, err := e.srv.ShareLevelsOf(ctx, "calendar", e.kim, map[string]int64{"100": e.alex, "101": e.alex, "200": e.kim})
	if err != nil || levels["100"] != read || levels["101"] != addonshare.None || levels["200"] != addonshare.Owner {
		t.Errorf("LevelsOf = %v, %v", levels, err)
	}
	if s, err := e.srv.SharedWith(ctx, "calendar", e.kim); err != nil || len(s) != 1 || s[0] != (addon.SharedObject{ObjectID: "100", Owner: addon.UserID(e.alex), Level: read}) {
		t.Errorf("SharedWith(kim) = %+v, %v", s, err)
	}
	if s, err := e.srv.SharedWith(ctx, "calendar", e.alex); err != nil || len(s) != 0 {
		t.Errorf("SharedWith(the owner) = %+v, %v; its own object is never listed", s, err)
	}

	// The highest level wins in SharedWith: max has edit through Club and
	// read in direct, on an object of alex's own.
	if _, err := e.set(ctx, "calendar", e.alex, e.alex, "102", false, shareGroup(8, edit), shareUser(e.maxID, read)); err != nil {
		t.Fatal(err)
	}
	if s, err := e.srv.SharedWith(ctx, "calendar", e.maxID); err != nil || len(s) != 1 || s[0] != (addon.SharedObject{ObjectID: "102", Owner: addon.UserID(e.alex), Level: edit}) {
		t.Errorf("SharedWith(max) = %+v, %v; want edit (group) over read (direct)", s, err)
	}
	want = append(want,
		`share.update alex 192.0.2.4 calendar {"group":"Club","kind":"group","new":"edit","old":null,"target":"102"}`,
		`share.update alex 192.0.2.4 calendar {"kind":"user","member":"max","new":"read","old":null,"target":"102"}`,
	)
	if tx, err := e.db.BeginTx(ctx, nil); err != nil {
		t.Fatal(err)
	} else if err := e.srv.ShareForgetIn(ctx, tx, "calendar", e.alex, "102"); err != nil {
		t.Fatal(err)
	} else if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	want = append(want, `share.forget alex 192.0.2.4 calendar {"count":2,"target":"102"}`)

	// The component closed to kim: nothing, neither level nor list. Closed
	// to alex only (S8): kim keeps her level, alex has none.
	e.exec(`INSERT INTO addon_access (addon_id, updated_at) VALUES ('calendar', 1)`)
	e.exec(`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES ('calendar', 'user', ?)`, e.alex)
	if l, err := e.srv.ShareLevelOf(ctx, "calendar", e.kim, e.alex, "100"); err != nil || l != addonshare.None {
		t.Errorf("closed to kim: LevelOf = %d, %v", l, err)
	}
	if s, err := e.srv.SharedWith(ctx, "calendar", e.kim); err != nil || len(s) != 0 {
		t.Errorf("closed to kim: SharedWith = %+v, %v", s, err)
	}
	if l, err := e.srv.ShareLevelOf(ctx, "calendar", e.alex, e.alex, "100"); err != nil || l != addonshare.Owner {
		t.Errorf("open to alex: LevelOf = %d, %v", l, err)
	}
	e.exec(`UPDATE addon_access_entries SET principal_type = 'group', principal_id = 7 WHERE addon_id = 'calendar'`)
	if l, err := e.srv.ShareLevelOf(ctx, "calendar", e.kim, e.alex, "100"); err != nil || l != read {
		t.Errorf("closed to the owner only: kim's LevelOf = %d, %v; want read (S8)", l, err)
	}
	if l, err := e.srv.ShareLevelOf(ctx, "calendar", e.alex, e.alex, "100"); err != nil || l != addonshare.None {
		t.Errorf("closed to the owner: its LevelOf = %d, %v", l, err)
	}
	e.exec(`DELETE FROM addon_access`)

	// A directory group emptied at the last sync: kim loses her level at
	// the next call; the group stays in the share, shown as missing.
	e.exec(`UPDATE groups SET source = 'ldap', external_id = 'cn=compta', directory_missing_since = 1 WHERE id = 7`)
	e.exec(`DELETE FROM group_members WHERE group_id = 7`)
	if l, err := e.srv.ShareLevelOf(ctx, "calendar", e.kim, e.alex, "100"); err != nil || l != addonshare.None {
		t.Errorf("emptied directory group: LevelOf = %d, %v", l, err)
	}
	if v, _ := e.srv.ShareOf(ctx, "calendar", "100"); !strings.Contains(shareViewsText(v), "group:Compta:1:missing") {
		t.Errorf("Of = %s, want the group shown as missing", shareViewsText(v))
	}

	// ForgetIn: one share.forget line with the count, by the actor given;
	// an object without entries writes nothing.
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.srv.ShareForgetIn(ctx, tx, "calendar", e.alex, "100"); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.ShareForgetIn(ctx, tx, "calendar", e.alex, "404"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if l := e.lines(); l[len(l)-1] != `share.forget alex 192.0.2.4 calendar {"count":3,"target":"100"}` || len(l) != len(want)+1 {
		t.Errorf("after ForgetIn: %s", strings.Join(l, "\n"))
	}
	if n := e.count(`SELECT count(*) FROM addon_shares`); n != 0 {
		t.Errorf("%d rows after ForgetIn", n)
	}
}

// refusalErr is the error of a Set where the owner names itself.
func shareSelfErr(e *sharesEnv, ctx context.Context) error {
	_, err := e.set(ctx, "calendar", e.alex, e.alex, "100", false, shareUser(e.alex, addonshare.Read))
	return err
}

// SharedWith reads the first 1,000 objects, by object id.
func TestSharesSharedWithBound(t *testing.T) {
	e := newSharesEnv(t)
	tx, err := e.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 1005 {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO addon_shares (addon_id, object_id, owner_id, principal_type, principal_id, level, created_at)
			VALUES ('reminders', ?, ?, 'user', ?, 'read', 1)`, fmt.Sprintf("%05d", i), e.alex, e.sam); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	s, err := e.srv.SharedWith(t.Context(), "reminders", e.sam)
	if err != nil || len(s) != 1000 || s[0].ObjectID != "00000" || s[999].ObjectID != "00999" {
		t.Fatalf("SharedWith = %d objects, %v", len(s), err)
	}
}

// The rows of a share go with the account or group that deletes them, on
// the real routes; a new group that takes the id of a deleted one inherits
// nothing.
func TestSharesDeletes(t *testing.T) {
	e := newSharesEnv(t)
	ins := func(object string, owner int64, kind string, id int64) {
		e.exec(`INSERT INTO addon_shares (addon_id, object_id, owner_id, principal_type, principal_id, level, created_at)
			VALUES ('calendar', ?, ?, ?, ?, 'read', 1)`, object, owner, kind, id)
	}
	ins("1", e.alex, "user", e.sam)
	ins("1", e.alex, "group", 7)
	ins("2", e.sam, "user", e.kim)
	ins("3", e.kim, "group", 8)
	rows := func() string {
		var s sql.NullString
		if err := e.db.QueryRowContext(t.Context(), `SELECT group_concat(object_id || ':' || principal_type, ' ') FROM
			(SELECT * FROM addon_shares ORDER BY object_id, principal_type)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s.String
	}
	del := func(path string) {
		t.Helper()
		rec := e.do(http.MethodDelete, path, nil, withCookie(e.admin))
		if rec.Code != http.StatusNoContent && rec.Code != http.StatusOK && rec.Code != http.StatusAccepted {
			t.Fatalf("DELETE %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	// sam deleted: named in 1 (entry gone), owner of 2 (rows gone).
	del(fmt.Sprintf("/api/v1/admin/users/%d", e.sam))
	if got := rows(); got != "1:group 3:group" {
		t.Fatalf("after sam is deleted: %q", got)
	}
	// The group Club deleted: its entry in 3 goes.
	del("/api/v1/admin/groups/8")
	if got := rows(); got != "1:group" {
		t.Fatalf("after Club is deleted: %q", got)
	}
	// A row left for group id 9 (by hand) is forgotten when a group takes 9.
	ins("4", e.kim, "group", 9)
	e.exec(`INSERT INTO groups (id, name) VALUES (9, 'Nouveau')`)
	if got := rows(); got != "1:group" {
		t.Fatalf("after a new group took id 9: %q", got)
	}
}

// TestMayPickPrincipals is the table of who may pick people (1.9.0):
// any of an administrator, a "Full control" entry, or a person who may
// share a calendar or a list.
func TestMayPickPrincipals(t *testing.T) {
	for i := range 8 {
		admin, full, share := i&4 != 0, i&2 != 0, i&1 != 0
		if got, want := mayPickPrincipals(admin, full, share), i != 0; got != want {
			t.Errorf("mayPickPrincipals(%v, %v, %v) = %v, want %v", admin, full, share, got, want)
		}
	}
}

// /principals is open to a person who may use Calendar or Reminders,
// running (1.9.0, question 1, option A); closed to tokens as before.
func TestListPrincipalsToShare(t *testing.T) {
	states := map[string]AddonState{"calendar": AddonRunning, "reminders": AddonRunning}
	e := newEnv(t, func(o *Options) { o.Addons = fakeAddons{states: states} })
	admin := e.setupAdmin()
	sam := e.createUser(admin, "sam", false)
	samC := sessionCookieOf(t, e.login("sam", userPassword, false))
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	want := func(name string, code int) {
		t.Helper()
		if got := e.do(http.MethodGet, "/api/v1/principals?q=", nil, withCookie(samC)).Code; got != code {
			t.Errorf("%s: %d, want %d", name, got, code)
		}
	}
	want("Calendar and Reminders open to sam", http.StatusOK)
	exec(`INSERT INTO addon_access (addon_id, updated_at) VALUES ('calendar', 1)`)
	want("Calendar closed to sam, Reminders open", http.StatusOK)
	exec(`INSERT INTO addon_access (addon_id, updated_at) VALUES ('reminders', 1)`)
	wantError(t, e.do(http.MethodGet, "/api/v1/principals?q=", nil, withCookie(samC)), http.StatusForbidden, "forbidden")
	if rec := e.do(http.MethodGet, "/api/v1/principals?q=", nil, withCookie(samC)); !strings.Contains(rec.Body.String(), "You cannot pick people.") {
		t.Errorf("the refusal: %s", rec.Body)
	}
	exec(`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES ('calendar', 'user', ?)`, sam)
	want("Calendar open to sam again", http.StatusOK)
	states["calendar"] = AddonAbsent
	want("Calendar removed, Reminders closed", http.StatusForbidden)
	states["calendar"] = AddonInError
	want("Calendar in error", http.StatusForbidden)
	states["calendar"] = AddonRunning
	want("Calendar running again", http.StatusOK)
	// A token never lists people, even of a person who may share.
	tok := e.newToken(samC, "read_write")
	wantError(t, e.do(http.MethodGet, "/api/v1/principals?q=", nil, bearer(tok.Secret)), http.StatusForbidden, "token_not_allowed")
}
