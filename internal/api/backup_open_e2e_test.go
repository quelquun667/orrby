package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// A backup without a passphrase from "Back up now", restored on a new
// server by the assistant, then the same with a passphrase: both restored
// servers are compared with each other and with the source, table by
// table, object by object, and the key.

// dumpDB is every row of every table of conn, as text, sorted; the tables
// in skip are left out, and the settings in skipSettings.
func dumpDB(t *testing.T, conn *sql.DB, skip, skipSettings []string) map[string][]string {
	t.Helper()
	rows, err := conn.QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	_ = rows.Close()
	out := map[string][]string{}
	for _, table := range tables {
		if slices.Contains(skip, table) {
			continue
		}
		r, err := conn.QueryContext(t.Context(), `SELECT * FROM "`+table+`"`) //nolint:gosec // a table name of the schema
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := r.Columns()
		var lines []string
		for r.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := r.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			if table == "settings" && slices.Contains(skipSettings, fmt.Sprint(vals[0])) {
				continue
			}
			parts := make([]string, len(vals))
			for i, v := range vals {
				if b, ok := v.([]byte); ok {
					v = string(b)
				}
				parts[i] = fmt.Sprintf("%s=%v", cols[i], v)
			}
			lines = append(lines, strings.Join(parts, "|"))
		}
		_ = r.Close()
		slices.Sort(lines)
		out[table] = lines
	}
	return out
}

func fileSum(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // a test's own file
	if err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// openRestoredServer is a server restored by the assistant, opened again.
type openRestoredServer struct {
	conn     *sql.DB
	files    *storage.Local
	dataDir  string
	manifest map[string]any
}

// restoreByAssistant restores archive on a new server as the assistant
// does: the manifest asked with passphrase "" first, then with pass when
// it says backup_passphrase_needed, then the restore (with baseURL, when
// set), then the restart. opts change the new server's options.
func restoreByAssistant(t *testing.T, archive []byte, pass string, baseURL *string, opts ...func(*Options)) openRestoredServer {
	t.Helper()
	dataDir := t.TempDir()
	var restarts atomic.Int32
	restarted := make(chan struct{}, 1)
	b := newServerB(t, dataDir, &restarts, restarted, opts...)
	b.origin = b.srv.envBaseURL // the page is at ORRBY_BASE_URL when opts set it
	body := map[string]any{"source": map[string]any{"upload": sendByTus(t, b, archive)}, "passphrase": ""}
	rec := b.do(http.MethodPost, "/api/v1/setup/restore/manifest", body)
	if pass != "" {
		wantBackupCode(t, rec, http.StatusBadRequest, "backup_passphrase_needed")
		body["passphrase"] = pass
		rec = b.do(http.MethodPost, "/api/v1/setup/restore/manifest", body)
	}
	wantStatus(t, rec, http.StatusOK)
	got := decodeJSONBody[map[string]any](t, rec)
	if baseURL != nil {
		body["baseUrl"] = *baseURL
	}
	wantStatus(t, b.do(http.MethodPost, "/api/v1/setup/restore", body), http.StatusAccepted)
	select {
	case <-restarted:
	case <-time.After(60 * time.Second):
		t.Fatal("the restore did not ask for a restart")
	}
	settle(b.srv)
	b.srv.Close()
	if ok, err := serverbackup.Recover(dataDir, slog.New(slog.DiscardHandler)); err != nil || !ok {
		t.Fatalf("Recover = %v, %v", ok, err)
	}
	conn, err := db.Open(filepath.Join(dataDir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	files, err := storage.NewLocal(filepath.Join(dataDir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	// The first start writes "restore done", with the protection.
	if _, err := PauseOffsiteAfterRestore(t.Context(), conn, slog.New(slog.DiscardHandler), "", audit.Event{At: time.Now(), Action: audit.BackupRestore}); err != nil {
		t.Fatal(err)
	}
	return openRestoredServer{conn: conn, files: files, dataDir: dataDir, manifest: got}
}

func TestServerBackupEndToEndOpen(t *testing.T) {
	a := newE2EServer(t)
	a.exec(`INSERT OR REPLACE INTO settings (key, value) VALUES (?, ?)`, baseURLSetting, "https://files.example.org")
	download := func(form url.Values) []byte {
		rec := a.do(http.MethodPost, "/api/v1/admin/backup", form.Encode(),
			withCookie(a.admin), withHeader("Content-Type", "application/x-www-form-urlencoded"))
		wantStatus(t, rec, http.StatusOK)
		return rec.Body.Bytes()
	}
	open := download(url.Values{"no_passphrase": {"1"}})
	enc := download(url.Values{"passphrase": {e2ePass}})
	for name, archive := range map[string][]byte{"open": open, "passphrase": enc} {
		p, err := serverbackup.Protection(strings.NewReader(string(archive)))
		t.Logf("archive %s: %d bytes, header protection %q (%v)", name, len(archive), p, err)
	}

	page := "http://192.0.2.10:8080"
	ro := restoreByAssistant(t, open, "", &page)
	re := restoreByAssistant(t, enc, e2ePass, nil)

	// The manifests: the same but the protection.
	for name, r := range map[string]openRestoredServer{"open": ro, "passphrase": re} {
		m, _ := r.manifest["manifest"].(map[string]any)
		t.Logf("%s: protection %v, manifest.protection %v, manifest.base_url %v, accounts %v, objects %v",
			name, r.manifest["protection"], m["protection"], m["base_url"], m["accounts"], m["objects"])
		if m["base_url"] != "https://files.example.org" {
			t.Errorf("%s: manifest.base_url = %v", name, m["base_url"])
		}
	}
	if ro.manifest["protection"] != serverbackup.ProtectionNone || re.manifest["protection"] != serverbackup.ProtectionPassphrase {
		t.Errorf("protections: open %v, passphrase %v", ro.manifest["protection"], re.manifest["protection"])
	}
	mo, _ := ro.manifest["manifest"].(map[string]any)
	me, _ := re.manifest["manifest"].(map[string]any)
	for k, v := range mo {
		if k == "protection" || k == "created_at" {
			continue
		}
		if fmt.Sprint(me[k]) != fmt.Sprint(v) {
			t.Errorf("manifest field %s: open %v, passphrase %v", k, v, me[k])
		}
	}

	// The databases: the source and the two restored ones, table by table.
	// Left out: the sessions and the audit log (they go on on the source),
	// the tokens a restore renews, and the address and protection marks
	// the restore writes.
	skip := []string{"sessions", "audit_log"}
	renewed := []string{baseURLSetting, restoreProtectionKey, SyncGenerationSetting, sweepTokenSetting, sweepNextTokenSetting}
	src := dumpDB(t, a.db, skip, renewed)
	do, de := dumpDB(t, ro.conn, skip, renewed), dumpDB(t, re.conn, skip, renewed)
	tables, same := 0, 0
	for table, rows := range src {
		tables++
		if !slices.Equal(do[table], de[table]) {
			t.Errorf("table %s: the two restored servers differ (%d and %d rows)", table, len(do[table]), len(de[table]))
			continue
		}
		if !slices.Equal(rows, do[table]) {
			t.Logf("table %s: the restored servers differ from the source (%d rows, %d at the source)", table, len(do[table]), len(rows))
			continue
		}
		same++
	}
	t.Logf("tables: %d compared, %d identical to the source in both", tables, same)
	if same != tables {
		t.Errorf("only %d of %d tables are identical to the source", same, tables)
	}
	// The address: kept by the passphrase one, replaced by the page's in
	// the open one.
	setting := func(conn *sql.DB, key string) string {
		var v string
		_ = conn.QueryRowContext(t.Context(), `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
		return v
	}
	if got := setting(ro.conn, baseURLSetting); got != page {
		t.Errorf("open: base_url = %q, want the page's", got)
	}
	if got := setting(re.conn, baseURLSetting); got != "https://files.example.org" {
		t.Errorf("passphrase: base_url = %q, want the backup's", got)
	}
	// The key, and each object.
	keySum := fileSum(t, a.srv.secretKeyPath)
	for name, r := range map[string]openRestoredServer{"open": ro, "passphrase": re} {
		if got := fileSum(t, filepath.Join(r.dataDir, "secret.key")); got != keySum {
			t.Errorf("%s: secret.key differs", name)
		}
		for key, want := range a.sums {
			obj, err := r.files.Open(t.Context(), key)
			if err != nil {
				t.Fatalf("%s: %s: %v", name, key, err)
			}
			data, err := io.ReadAll(obj)
			_ = obj.Close()
			s := sha256.Sum256(data)
			if err != nil || hex.EncodeToString(s[:]) != want {
				t.Errorf("%s: %s: another content", name, key)
			}
		}
		var prot string
		_ = r.conn.QueryRowContext(t.Context(), `SELECT json_extract(details, '$.protection') FROM audit_log WHERE action = 'backup.restore'`).Scan(&prot)
		t.Logf("%s: secret.key and %d objects identical to the source; backup.restore protection %q", name, len(a.sums), prot)
		if want := map[string]string{"open": "none", "passphrase": "passphrase"}[name]; prot != want {
			t.Errorf("%s: backup.restore protection = %q, want %q", name, prot, want)
		}
	}
}

// The address a restore chooses is in effect at the restart (in the same
// process, Done opens the restored database with a new Server, which reads
// base_url): a sign-in from the page's address is accepted, one from the
// backup's is refused as cross-origin. With ORRBY_BASE_URL set on the new
// server, the choice is ignored: the restored database keeps the backup's.
func TestRestoredAddressInEffectAfterTheRestart(t *testing.T) {
	a := newE2EServer(t)
	const backupBase = "https://files.example.org"
	a.exec(`INSERT OR REPLACE INTO settings (key, value) VALUES (?, ?)`, baseURLSetting, backupBase)
	rec := a.do(http.MethodPost, "/api/v1/admin/backup", url.Values{"no_passphrase": {"1"}}.Encode(),
		withCookie(a.admin), withHeader("Content-Type", "application/x-www-form-urlencoded"))
	wantStatus(t, rec, http.StatusOK)
	archive := rec.Body.Bytes()

	page := "http://192.0.2.10:8080"
	ro := restoreByAssistant(t, archive, "", &page)
	b := newEnv(t, func(o *Options) { o.DB, o.DataDir, o.Storage = ro.conn, ro.dataDir, ro.files })
	if got := b.srv.baseURL(); got != page {
		t.Fatalf("address in effect after the restart = %q, want the page's %q", got, page)
	}
	wantStatus(t, b.login("admin", adminPassword, false, withHeader("Origin", page)), http.StatusOK)
	refused := b.login("admin", adminPassword, false, withHeader("Origin", backupBase))
	wantStatus(t, refused, http.StatusForbidden)
	if !strings.Contains(refused.Body.String(), "cross_origin") {
		t.Errorf("refusal from the backup's address: %s", refused.Body.String())
	}

	env := restoreByAssistant(t, archive, "", &page, func(o *Options) { o.BaseURL = "https://env.example.org" })
	var kept string
	if err := env.conn.QueryRowContext(t.Context(), `SELECT value FROM settings WHERE key = ?`, baseURLSetting).Scan(&kept); err != nil || kept != backupBase {
		t.Errorf("ORRBY_BASE_URL set: restored base_url = %q (%v), want the backup's %q", kept, err, backupBase)
	}
}

