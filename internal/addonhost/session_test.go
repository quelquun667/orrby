package addonhost

import (
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
)

// Caller hands on the request's session, and SessionAlive reads it again:
// false once the session is ended, the account disabled or deleted, and
// for a new account that took the id of a deleted one.
func TestHostSessionAlive(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "probe")
	probe := &fake{id: "probe"}
	reg, _ := newRegistryWith(t, database, nil, probe)
	if err := reg.Boot(t.Context(), fakeCore{}); err != nil {
		t.Fatal(err)
	}
	h := *probe.host.Load()
	ctx := t.Context()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	alive := func(id addon.UserID, session string) bool {
		t.Helper()
		ok, err := h.SessionAlive(ctx, id, session)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	session := func(id int64, hash []byte) string {
		t.Helper()
		exec(`INSERT INTO sessions (user_id, token_hash, expires_at) VALUES (?, ?, unixepoch() + 3600)`, id, hash)
		a, ok := h.Caller(api.ContextWithSession(ctx, store.User{ID: id, Username: "alex"}, hash))
		if !ok || a.Session == "" {
			t.Fatalf("Caller: %+v %v, want a session", a, ok)
		}
		return a.Session
	}
	exec(`INSERT INTO users (id, username) VALUES (7, 'alex'), (8, 'camille')`)

	s := session(7, []byte{1, 2, 3})
	if !alive(7, s) {
		t.Error("a live session is not alive")
	}
	if alive(8, s) {
		t.Error("the session of account 7 is alive for account 8")
	}
	for _, bad := range []string{"", "zz", "0102"} {
		if alive(7, bad) {
			t.Errorf("session %q is alive", bad)
		}
	}
	exec(`DELETE FROM sessions WHERE user_id = 7`)
	if alive(7, s) {
		t.Error("an ended session is still alive")
	}

	s = session(7, []byte{4, 5, 6})
	exec(`UPDATE users SET disabled = 1 WHERE id = 7`)
	if alive(7, s) {
		t.Error("the session of a disabled account is still alive")
	}
	exec(`UPDATE users SET disabled = 0 WHERE id = 7`)
	if !alive(7, s) {
		t.Error("the session is not alive once the account is enabled again")
	}

	s = session(7, []byte{7, 8, 9})
	exec(`DELETE FROM users WHERE id = 7`)
	if alive(7, s) {
		t.Error("the session of a deleted account is still alive")
	}
	exec(`INSERT INTO users (id, username) VALUES (7, 'someone')`)
	if alive(7, s) {
		t.Error("the old session is alive for the new account that took its id")
	}
	exec(`INSERT INTO sessions (user_id, token_hash, expires_at) VALUES (7, X'0a0b', unixepoch() - 1)`)
	if alive(7, "0a0b") {
		t.Error("an expired session is alive")
	}
}

// Caller says whether the request was made with an API token, and never
// gives an administrator's rights to such a request: the addon refuses what
// a token does not own (the import of Windows rights, F2).
func TestCallerMarksATokenRequest(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "probe")
	probe := &fake{id: "probe"}
	reg, _ := newRegistryWith(t, database, nil, probe)
	if err := reg.Boot(t.Context(), fakeCore{}); err != nil {
		t.Fatal(err)
	}
	h := *probe.host.Load()
	admin := store.User{ID: 7, Username: "alex", IsAdmin: true}

	a, ok := h.Caller(api.ContextWithAPIToken(t.Context(), admin))
	if !ok || !a.ByToken || a.IsAdmin {
		t.Errorf("a token request: %+v %v, want ByToken and not IsAdmin", a, ok)
	}
	a, ok = h.Caller(api.ContextWithUser(t.Context(), admin))
	if !ok || a.ByToken || !a.IsAdmin {
		t.Errorf("a session request: %+v %v, want an administrator, not ByToken", a, ok)
	}
}
