package api

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/storage"
)

// BenchmarkAddonAllowed is the cost of the guard (#78, "Cost"): 10 000
// accounts, 300 groups, a rule of 200 entries on notes, an account in 50
// groups let in by one group of the rule only; reminders has no rule
// (everyone). "gate" is one request of /auth/me, search or links: the
// rules read once, then 12 components asked.
//
//	go test -run '^$' -bench BenchmarkAddonAllowed -benchtime 3s ./internal/api/
func BenchmarkAddonAllowed(b *testing.B) {
	src, err := templateDB()
	if err != nil {
		b.Fatal(err)
	}
	data, err := os.ReadFile(src) //nolint:gosec // G304: the package's own temporary file
	if err != nil {
		b.Fatal(err)
	}
	path := filepath.Join(b.TempDir(), "orrby.db")
	if err := os.WriteFile(path, data, 0o600); err != nil { //nolint:gosec // G703: the benchmark's own temporary directory
		b.Fatal(err)
	}
	conn, err := db.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = conn.Close() })
	blobs, err := storage.NewLocal(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	srv, err := NewServer(Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: conn,
		MountsDir: b.TempDir(), PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, Storage: blobs, UploadDir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(srv.Close)

	ctx := b.Context()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	exec := func(q string, args ...any) {
		b.Helper()
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			b.Fatalf("%s: %v", q, err)
		}
	}
	const who = 5000
	for g := 1; g <= 300; g++ {
		exec(`INSERT INTO groups (id, name) VALUES (?, ?)`, g, "group"+strconv.Itoa(g))
	}
	for u := 1; u <= 10000; u++ {
		exec(`INSERT OR IGNORE INTO users (id, username) VALUES (?, ?)`, u, "user"+strconv.Itoa(u))
		if u != who {
			exec(`INSERT INTO group_members (group_id, user_id) VALUES (?, ?)`, u%300+1, u)
		}
	}
	for g := 1; g <= 50; g++ {
		exec(`INSERT OR IGNORE INTO group_members (group_id, user_id) VALUES (?, ?)`, g, who)
	}
	// notes: 99 accounts (not who), the group 50 (who is in it) and 100
	// groups who is not in: 200 entries.
	exec(`INSERT INTO addon_access (addon_id, updated_at) VALUES ('notes', 1)`)
	for u := 1; u <= 99; u++ {
		exec(`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES ('notes', 'user', ?)`, u)
	}
	exec(`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES ('notes', 'group', 50)`)
	for g := 151; g <= 250; g++ {
		exec(`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES ('notes', 'group', ?)`, g)
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	if ok, err := srv.AddonAllowed(ctx, who, "notes"); err != nil || !ok {
		b.Fatalf("the account in the group 50: %v, %v", ok, err)
	}
	if ok, err := srv.AddonAllowed(ctx, 10000, "notes"); err != nil || ok {
		b.Fatalf("an account outside the rule: %v, %v", ok, err)
	}

	for _, c := range []struct{ name, id string }{{"everyone", "reminders"}, {"chosen rule", "notes"}} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if ok, err := srv.AddonAllowed(ctx, who, c.id); err != nil || !ok {
					b.Fatal(ok, err)
				}
			}
		})
	}
	ids := []string{"notes", "calendar", "reminders", "caldav", "videopreviews", "convert", "devices", "history", "webdav", "ldap", "sso", "ntfsimport"}
	b.Run("gate, 12 components", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			g, err := srv.addonGateFor(ctx, who)
			if err != nil {
				b.Fatal(err)
			}
			for _, id := range ids {
				if ok, err := g.allowed(ctx, id); err != nil || !ok {
					b.Fatal(id, ok, err)
				}
			}
		}
	})
}
