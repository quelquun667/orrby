package db

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// The upgrade to the share links (30, #245): the server's default of the
// permission "Create links" is written from the setup's audience, a new
// installation (no audience yet) gets none, and the tables' rules hold.
func TestShareLinksUpgradeFrom29(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		audience string // "" for an installation not set up yet
		want     string // "" for no row
	}{
		{"personal", "everyone"},
		{"team", "allowed_only"},
		{"", ""},
	} {
		d, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
		if err != nil {
			t.Fatal(err)
		}
		upTo29 := migrationsWhere(func(n string) bool { return n < "00030" }, nil)
		if v, err := migrate(ctx, d, upTo29, t.TempDir(), time.Now, nil); err != nil || v != 29 {
			t.Fatalf("0.4: schema %d, %v", v, err)
		}
		if c.audience != "" {
			if _, err := d.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('audience', ?)`, c.audience); err != nil {
				t.Fatal(err)
			}
		}
		// A used installation: an account, a space with a node and another
		// setting, which must come through the upgrade untouched.
		for _, q := range []string{
			`INSERT INTO users (id, username, password_hash) VALUES (7, 'alex', 'h')`,
			`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 7)`,
			`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('n', 1, 'Docs', 1)`,
			`INSERT INTO settings (key, value) VALUES ('site_name', 'Home')`,
		} {
			if _, err := d.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		if v, err := migrate(ctx, d, embedded(), t.TempDir(), time.Now, nil); err != nil || v < 30 {
			t.Fatalf("migration from 29: schema %d, %v", v, err)
		}
		var kept int
		err = d.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM users WHERE username = 'alex')
			+ (SELECT count(*) FROM nodes WHERE id = 'n')
			+ (SELECT count(*) FROM settings WHERE key = 'site_name' AND value = 'Home')`).Scan(&kept)
		if err != nil || kept != 3 {
			t.Errorf("rows kept through the upgrade: %d of 3, %v", kept, err)
		}
		var got string
		err = d.QueryRowContext(ctx, `SELECT ifnull((SELECT value FROM settings WHERE key = 'link_creation_default'), '')`).Scan(&got)
		if err != nil || got != c.want {
			t.Errorf("audience %q: link_creation_default = %q, %v; want %q", c.audience, got, err, c.want)
		}

		exec := func(q string, args ...any) error { _, err := d.ExecContext(ctx, q, args...); return err }
		hash := make([]byte, 32)
		if err := exec(`INSERT INTO share_links (kind, token_hash, node_id, created_by, created_at) VALUES ('share', ?, 'n', 7, 1)`, hash); err != nil {
			t.Fatal(err)
		}
		if exec(`INSERT INTO share_links (kind, token_hash, node_id, created_by, created_at) VALUES ('share', ?, 'n', 7, 1)`, hash) == nil {
			t.Error("two links share one token hash")
		}
		hash[0] = 1
		if exec(`INSERT INTO share_links (kind, token_hash, node_id, created_by, created_at) VALUES ('other', ?, 'n', 7, 1)`, hash) == nil {
			t.Error("a link of an unknown kind")
		}
		if exec(`INSERT INTO share_links (kind, token_hash, node_id, created_by, created_at, max_downloads) VALUES ('share', ?, 'n', 7, 1, 0)`, hash) == nil {
			t.Error("a limit of 0 downloads")
		}
		if exec(`INSERT INTO share_links (kind, token_hash, node_id, created_by, created_at) VALUES ('share', x'00', 'n', 7, 1)`) == nil {
			t.Error("a token hash that is not 32 bytes")
		}
		if exec(`INSERT INTO link_permissions VALUES ('user', 7, 'allowed')`) != nil ||
			exec(`INSERT INTO link_permissions VALUES ('group', 7, 'forbidden')`) != nil {
			t.Error("a person's and a group's setting under the same id")
		}
		if exec(`INSERT INTO link_permissions VALUES ('user', 7, 'forbidden')`) == nil {
			t.Error("two settings for one person")
		}
		if exec(`INSERT INTO link_permissions VALUES ('user', 8, 'default')`) == nil {
			t.Error("a stored 'default'")
		}
		_ = d.Close()
	}
}
