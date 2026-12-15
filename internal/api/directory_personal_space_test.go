package api

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/directory"
)

// createDirectoryAccounts creates mia by a directory sync, sarah by a
// directory sign-in on the fly and noa by single sign-on.
func createDirectoryAccounts(t *testing.T, mounted bool) *testEnv {
	t.Helper()
	f := &fakeDirectory{verify: dirOK("g-sarah", "sarah", true)}
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: "https://idp.example", Subject: "sub-9", Nonce: l.Nonce, Username: "noa", Allowed: true}, nil
	}
	e, _ := newDirEnv(t, f)
	e.useBaseURL("https://orrby.example")
	// The version history records: a new space is followed from its creation.
	e.exec(`INSERT INTO history_spaces (space_id, recording, floor_at) SELECT id, 1, 0 FROM spaces ORDER BY id LIMIT 1`)
	if mounted {
		e.exec(`INSERT OR REPLACE INTO settings (key, value) VALUES ('storage_mode', 'mounted')`)
	}
	ctx := context.Background()
	tx, err := e.srv.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.srv.gate.Track(tx)()
	rep, err := directory.Apply(ctx, e.srv.gate, tx, directory.KindLDAP, addon.Snapshot{Users: []addon.DirectoryUser{
		{ExternalID: "g-lou", Username: "lou"}, {ExternalID: "g-mia", Username: "mia"},
	}}, time.Now(), false)
	if err != nil || rep.Created != 1 {
		_ = tx.Rollback()
		t.Fatalf("sync: %+v %v", rep, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, e.login("sarah", "Directory-pass1", false), http.StatusOK)
	c := ssoStartFor(t, e, "/")
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/callback?code=c&state="+url.QueryEscape(f.started.State), nil, withCookie(c))
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Fatalf("SSO sign-in sent to %q", loc)
	}
	return e
}

func spacesOf(e *testEnv, name string) int {
	return e.count(`SELECT count(*) FROM spaces s JOIN users u ON u.id = s.owner_id
		JOIN history_spaces h ON h.space_id = s.id AND h.recording = 1
		WHERE u.username = '` + name + `' AND s.type = 'managed' AND s.name = u.username`)
}

func TestDirectoryAccountsGetTheirPersonalSpace(t *testing.T) {
	e := createDirectoryAccounts(t, false)
	for _, name := range []string{"mia", "sarah", "noa"} {
		if n := spacesOf(e, name); n != 1 {
			t.Errorf("%s has %d personal spaces followed by the history, want 1", name, n)
		}
	}
}

func TestDirectoryAccountsHaveNoSpaceWhenMounted(t *testing.T) {
	e := createDirectoryAccounts(t, true)
	for _, name := range []string{"mia", "sarah", "noa"} {
		if n := e.count(`SELECT count(*) FROM spaces s JOIN users u ON u.id = s.owner_id WHERE u.username = '` + name + `'`); n != 0 {
			t.Errorf("%s has %d spaces in the mounted mode, want 0", name, n)
		}
	}
}
