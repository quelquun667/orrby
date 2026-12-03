package db_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
)

func newStore(t *testing.T) (*store.Queries, *sql.DB) {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := db.Migrate(context.Background(), conn, t.TempDir(), nil); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	return store.New(conn), conn
}

func TestUserQueries(t *testing.T) {
	ctx := context.Background()
	q, _ := newStore(t)

	alice, err := q.CreateUser(ctx, store.CreateUserParams{
		Username:     "Alice",
		PasswordHash: sql.NullString{String: "argon2id$hash", Valid: true},
		IsAdmin:      true,
		Source:       "local",
	})
	if err != nil {
		t.Fatalf("CreateUser() error = %v", err)
	}
	if alice.ID == 0 || !alice.IsAdmin || alice.Disabled || alice.CreatedAt == 0 {
		t.Errorf("CreateUser() = %+v", alice)
	}
	bob, err := q.CreateUser(ctx, store.CreateUserParams{
		Username:   "bob",
		Source:     "ldap",
		ExternalID: sql.NullString{String: "uid=bob", Valid: true},
		QuotaBytes: sql.NullInt64{Int64: 1 << 30, Valid: true},
	})
	if err != nil {
		t.Fatalf("CreateUser(ldap) error = %v", err)
	}

	if got, err := q.GetUserByUsername(ctx, "alice"); err != nil || got.ID != alice.ID {
		t.Errorf("GetUserByUsername(alice) = %d, %v; want %d (case-insensitive)", got.ID, err, alice.ID)
	}
	if got, err := q.GetUserByID(ctx, bob.ID); err != nil || got.Username != "bob" || got.PasswordHash.Valid {
		t.Errorf("GetUserByID(bob) = %+v, %v", got, err)
	}
	if _, err := q.GetUserByUsername(ctx, "nobody"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("GetUserByUsername(nobody) error = %v, want sql.ErrNoRows", err)
	}

	users, err := q.ListUsers(ctx)
	if err != nil || len(users) != 2 || users[0].Username != "Alice" || users[1].Username != "bob" {
		t.Errorf("ListUsers() = %+v, %v", users, err)
	}
	if n, err := q.CountUsers(ctx); err != nil || n != 2 {
		t.Errorf("CountUsers() = %d, %v; want 2", n, err)
	}

	if n, err := q.SetUserDisabled(ctx, store.SetUserDisabledParams{Disabled: true, ID: bob.ID}); err != nil || n != 1 {
		t.Fatalf("SetUserDisabled() = %d, %v", n, err)
	}
	if got, _ := q.GetUserByID(ctx, bob.ID); !got.Disabled {
		t.Error("bob is not disabled")
	}
	if n, err := q.SetUserDisabled(ctx, store.SetUserDisabledParams{Disabled: true, ID: 999}); err != nil || n != 0 {
		t.Errorf("SetUserDisabled(unknown) = %d, %v; want 0 rows", n, err)
	}
}

func TestUserGroupIDs(t *testing.T) {
	ctx := context.Background()
	q, conn := newStore(t)
	u, err := q.CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO groups (id, name) VALUES (7, 'trainees'), (3, 'everyone'), (9, 'hr');
		INSERT INTO group_members (group_id, user_id) VALUES (7, ?), (3, ?)`, u.ID, u.ID); err != nil {
		t.Fatal(err)
	}

	ids, err := q.ListUserGroupIDs(ctx, u.ID)
	if err != nil || len(ids) != 2 || ids[0] != 3 || ids[1] != 7 {
		t.Errorf("ListUserGroupIDs() = %v, %v; want [3 7]", ids, err)
	}
}

func TestSessionQueries(t *testing.T) {
	ctx := context.Background()
	q, _ := newStore(t)
	u, err := q.CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local"})
	if err != nil {
		t.Fatal(err)
	}

	live, err := q.CreateSession(ctx, store.CreateSessionParams{
		UserID: u.ID, TokenHash: []byte("live"), ExpiresAt: 2000, UserAgent: "test", Ip: "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}
	if _, err := q.CreateSession(ctx, store.CreateSessionParams{UserID: u.ID, TokenHash: []byte("old"), ExpiresAt: 1000}); err != nil {
		t.Fatal(err)
	}

	got, err := q.GetSessionByTokenHash(ctx, store.GetSessionByTokenHashParams{TokenHash: []byte("live"), Now: 1500})
	if err != nil || got.ID != live.ID || got.UserID != u.ID || got.UserAgent != "test" {
		t.Errorf("GetSessionByTokenHash(live) = %+v, %v", got, err)
	}
	if _, err := q.GetSessionByTokenHash(ctx, store.GetSessionByTokenHashParams{TokenHash: []byte("old"), Now: 1500}); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("GetSessionByTokenHash(expired) error = %v, want sql.ErrNoRows", err)
	}

	if n, err := q.DeleteExpiredSessions(ctx, 1500); err != nil || n != 1 {
		t.Errorf("DeleteExpiredSessions() = %d, %v; want 1", n, err)
	}
	if err := q.DeleteSession(ctx, []byte("live")); err != nil {
		t.Fatalf("DeleteSession() error = %v", err)
	}
	if _, err := q.GetSessionByTokenHash(ctx, store.GetSessionByTokenHashParams{TokenHash: []byte("live"), Now: 1500}); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("session still there after DeleteSession: %v", err)
	}
}

func TestSettingQueries(t *testing.T) {
	ctx := context.Background()
	q, _ := newStore(t)

	if _, err := q.GetSetting(ctx, "setup_done"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("GetSetting(missing) error = %v, want sql.ErrNoRows", err)
	}
	for _, v := range []string{"personal", "team"} {
		if err := q.SetSetting(ctx, store.SetSettingParams{Key: "audience", Value: v}); err != nil {
			t.Fatalf("SetSetting(audience=%s) error = %v", v, err)
		}
		if got, err := q.GetSetting(ctx, "audience"); err != nil || got != v {
			t.Errorf("GetSetting(audience) = %q, %v; want %q", got, err, v)
		}
	}
	if err := q.SetSetting(ctx, store.SetSettingParams{Key: "audience", Value: "nobody"}); err == nil {
		t.Error("SetSetting(audience=nobody) was accepted")
	}
}

func TestSpaceAndACLQueries(t *testing.T) {
	ctx := context.Background()
	q, conn := newStore(t)
	u, err := q.CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local"})
	if err != nil {
		t.Fatal(err)
	}

	personal, err := q.CreateSpace(ctx, store.CreateSpaceParams{
		Name: "My files", Type: "managed", OwnerID: sql.NullInt64{Int64: u.ID, Valid: true},
	})
	if err != nil {
		t.Fatalf("CreateSpace(personal) error = %v", err)
	}
	films, err := q.CreateSpace(ctx, store.CreateSpaceParams{
		Name: "Films", Type: "mounted", RootPath: sql.NullString{String: "/mnt/films", Valid: true}, ReadOnly: true,
	})
	if err != nil {
		t.Fatalf("CreateSpace(mounted) error = %v", err)
	}
	spaces, err := q.ListSpaces(ctx)
	if err != nil || len(spaces) != 2 || spaces[0].ID != films.ID || spaces[1].ID != personal.ID || !spaces[0].ReadOnly {
		t.Errorf("ListSpaces() = %+v, %v", spaces, err)
	}

	set := func(ptype string, pid int64, level string) {
		t.Helper()
		if err := q.SetSpaceRootACL(ctx, store.SetSpaceRootACLParams{
			SpaceID: films.ID, PrincipalType: ptype, PrincipalID: pid, Level: level,
		}); err != nil {
			t.Fatalf("SetSpaceRootACL(%s %d %s) error = %v", ptype, pid, level, err)
		}
	}
	set("user", u.ID, "read")
	set("group", 4, "write")
	set("user", u.ID, "full") // replaces the first entry

	// A node entry for the same person is not a root entry.
	if _, err := conn.ExecContext(ctx, `INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('n1', ?, 'Old', 1);
		INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, 'n1', 'user', ?, 'none')`,
		films.ID, films.ID, u.ID); err != nil {
		t.Fatal(err)
	}

	entries, err := q.ListSpaceRootACL(ctx, films.ID)
	if err != nil || len(entries) != 2 {
		t.Fatalf("ListSpaceRootACL() = %+v, %v; want 2 entries", entries, err)
	}
	if e := entries[0]; e.PrincipalType != "group" || e.PrincipalID != 4 || e.Level != "write" || e.NodeID.Valid {
		t.Errorf("entries[0] = %+v", e)
	}
	if e := entries[1]; e.PrincipalType != "user" || e.PrincipalID != u.ID || e.Level != "full" {
		t.Errorf("entries[1] = %+v", e)
	}

	if err := q.SetSpaceRootACL(ctx, store.SetSpaceRootACLParams{SpaceID: films.ID, PrincipalType: "user", PrincipalID: u.ID, Level: "owner"}); err == nil {
		t.Error("SetSpaceRootACL(level=owner) was accepted")
	}

	n, err := q.DeleteSpaceRootACL(ctx, store.DeleteSpaceRootACLParams{SpaceID: films.ID, PrincipalType: "group", PrincipalID: 4})
	if err != nil || n != 1 {
		t.Errorf("DeleteSpaceRootACL() = %d, %v; want 1", n, err)
	}
	if entries, _ := q.ListSpaceRootACL(ctx, films.ID); len(entries) != 1 {
		t.Errorf("after delete: %d root entries, want 1", len(entries))
	}
}

// A TOTP step is accepted once: the guard of UseTOTPStep refuses the step
// recorded and any earlier one, so no code works twice.
func TestUseTOTPStepOnce(t *testing.T) {
	ctx := context.Background()
	q, _ := newStore(t)
	u, err := q.CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.CreateUserTOTP(ctx, store.CreateUserTOTPParams{UserID: u.ID, LastStep: 100}); err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		step int64
		want int64
	}{{101, 1}, {101, 0}, {100, 0}, {102, 1}} {
		n, err := q.UseTOTPStep(ctx, store.UseTOTPStepParams{Step: tc.step, UserID: u.ID})
		if err != nil {
			t.Fatal(err)
		}
		if n != tc.want {
			t.Errorf("call %d (step %d): %d rows, want %d", i, tc.step, n, tc.want)
		}
	}
	row, err := q.GetUserTOTP(ctx, u.ID)
	if err != nil || row.LastStep != 102 {
		t.Errorf("last_step = %d, %v; want 102", row.LastStep, err)
	}
}
