package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

const (
	// userSecrets counts the stored secrets, not the store's own rows ("_...").
	userSecrets   = `SELECT COUNT(*) FROM secrets WHERE name NOT LIKE '\_%' ESCAPE '\'` //nolint:gosec // a query, not a credential
	testAccessKey = "AKIA-TEST-ACCESS"
	testSecretKey = "very-secret-key-value"
)

// s3World is what the S3 tests fake: the test answer, the storage built,
// the resolver.
type s3World struct {
	mu     sync.Mutex
	tested []storage.S3Config
	fail   bool // the credentials step fails
	local  string
}

func (w *s3World) testS3(_ context.Context, cfg storage.S3Config) storage.S3TestReport {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tested = append(w.tested, cfg)
	steps := []storage.S3StepResult{
		{Step: storage.S3StepReach, Outcome: storage.S3OK},
		{Step: storage.S3StepClock, Outcome: storage.S3OK},
		{Step: storage.S3StepCredentials, Outcome: storage.S3OK},
		{Step: storage.S3StepBucket, Outcome: storage.S3OK},
	}
	if w.fail {
		steps[2] = storage.S3StepResult{Step: storage.S3StepCredentials, Outcome: storage.S3Failed, Reason: storage.S3ReasonSignature}
		steps[3].Outcome = storage.S3Skipped
	}
	return storage.S3TestReport{Steps: steps, ClockKnown: true}
}

func (w *s3World) calls() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.tested)
}

// fake installs the world in a server: S3 tests, an S3 storage that is a
// local one, a resolver that knows a few names.
func (w *s3World) fake(t *testing.T, srv *Server) {
	t.Helper()
	srv.checker.TestS3 = w.testS3
	srv.checker.Disk = func(string) (checkup.DiskUsage, error) {
		return checkup.DiskUsage{Total: 100 * checkup.GiB, Free: 60 * checkup.GiB}, nil
	}
	srv.newS3 = func(storage.S3Config) (storage.Storage, error) { return storage.NewLocal(w.local) }
	srv.lookupIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "minio.lan":
			return []netip.Addr{netip.MustParseAddr("192.168.1.20")}, nil
		case "metadata.evil":
			return []netip.Addr{netip.MustParseAddr("192.168.1.21"), netip.MustParseAddr("169.254.169.254")}, nil
		}
		return nil, errors.New("no such host")
	}
}

type storageEnv struct {
	*testEnv
	world   *s3World
	dataDir string
	keyPath string
	vault   *secrets.Store
}

// newStorageEnv is newEnv with a data directory and a secrets store.
func newStorageEnv(t *testing.T, keyPath string) *storageEnv {
	t.Helper()
	se := &storageEnv{world: &s3World{local: t.TempDir()}, dataDir: t.TempDir(), keyPath: keyPath}
	if se.keyPath == "" {
		se.keyPath = filepath.Join(se.dataDir, "secret.key")
	}
	se.testEnv = newEnv(t, func(o *Options) {
		v, err := secrets.Open(t.Context(), o.DB, slog.New(slog.DiscardHandler), se.keyPath)
		if err != nil {
			t.Fatal(err)
		}
		se.vault = v
		o.Secrets, o.DataDir, o.SecretKeyPath = v, se.dataDir, se.keyPath
	})
	se.world.fake(t, se.srv)
	return se
}

// reopen starts a new server on the same database and data directory, the
// way main.go does: secrets.Open, storage.Select, a Holder.
func (se *storageEnv) reopen(t *testing.T) {
	t.Helper()
	v, err := secrets.Open(t.Context(), se.db, slog.New(slog.DiscardHandler), se.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	chosen, status, err := storage.Select(t.Context(), se.srv.q, v, filepath.Join(se.dataDir, "files"))
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	srv, err := NewServer(Options{
		Logger: slog.New(slog.DiscardHandler), DB: se.db, MountsDir: se.mounts,
		PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1},
		Storage:        storage.NewHolder(chosen, status), UploadDir: t.TempDir(),
		Secrets: v, DataDir: se.dataDir, SecretKeyPath: se.keyPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.now = se.srv.now
	se.srv, se.vault = srv, v
	se.h = srv.Handler(testFrontend)
	se.world.fake(t, srv)
}

func s3SetupBody() map[string]any {
	b := setupBody("admin")
	b["storage"] = map[string]any{"mode": "managed", "backend": "s3", "s3": map[string]any{
		"endpoint": "http://minio.lan:9000", "bucket": "orrby", "prefix": "/main", "pathStyle": true,
		"accessKey": testAccessKey, "secretKey": testSecretKey,
	}}
	return b
}

func decodeInto[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(rec.Body).Decode(&v); err != nil {
		t.Fatalf("decode %T: %v", v, err)
	}
	return v
}

func findingOf(findings []checkup.Finding, id string) checkup.Finding {
	for _, f := range findings {
		if f.ID == id {
			return f
		}
	}
	return checkup.Finding{}
}

func TestStorageDecisions(t *testing.T) {
	if !storageServes(storage.Status{Kind: storage.KindS3, State: storage.StateReady}) ||
		storageServes(storage.Status{Kind: storage.KindS3, State: storage.StateVaultLocked}) ||
		storageServes(storage.Status{Kind: storage.KindS3, State: storage.StateKeysMissing}) {
		t.Error("storageServes")
	}
	if keysRefusal(storage.KindLocal, false) != errBackendLocked || keysRefusal(storage.KindS3, true) != errVaultLocked ||
		keysRefusal(storage.KindS3, false) != nil {
		t.Error("keysRefusal")
	}
	// Local and locked: the backend is the answer, there is nothing to unlock for.
	if keysRefusal(storage.KindLocal, true) != errBackendLocked {
		t.Error("keysRefusal order")
	}
	// Decision of 15/11/2026: a fingerprint of the secrets instead of their count.
	two := vaultJSON{Locked: true, Secrets: []vaultEntryJSON{{Name: "a"}, {Name: "b"}}}
	two.Fingerprint = vaultFingerprint(two.Secrets, nil)
	if ae := resetRefusal(vaultResetRequest{Fingerprint: two.Fingerprint}, two); ae == nil || ae.fields["confirm"] != auth.FieldRequired {
		t.Errorf("unconfirmed reset: %v", ae)
	}
	if resetRefusal(vaultResetRequest{Confirm: true, Fingerprint: "stale"}, two) != errVaultChanged ||
		resetRefusal(vaultResetRequest{Confirm: true, Fingerprint: two.Fingerprint}, two) != nil {
		t.Error("resetRefusal")
	}
	for addr, blocked := range map[string]bool{
		"169.254.169.254": true, "fe80::1": true, "0.0.0.0": true, "::": true, "224.0.0.1": true,
		"fd00:ec2::254": true, "::ffff:169.254.169.254": true,
		"192.168.1.20": false, "10.0.0.5": false, "127.0.0.1": false, "::1": false, "203.0.113.7": false,
	} {
		if blockedAddr(netip.MustParseAddr(addr)) != blocked {
			t.Errorf("blockedAddr(%s) = %v", addr, !blocked)
		}
	}
	if !noProblem([]checkup.Finding{{Status: checkup.Warning}, {Status: checkup.Unchecked}}) ||
		noProblem([]checkup.Finding{{Status: checkup.OK}, {Status: checkup.Problem}}) {
		t.Error("noProblem")
	}
	proxy := []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.RemoteAddr = "172.19.0.2:5000"
	if _, ok := untrustedProxyPeer(r, proxy); ok {
		t.Error("no proxy header, still a proxy")
	}
	r.Header.Set("X-Forwarded-Proto", "https")
	if peer, ok := untrustedProxyPeer(r, proxy); !ok || peer != "172.19.0.2" {
		t.Errorf("undeclared proxy: %q %v", peer, ok)
	}
	r.RemoteAddr = "172.18.0.3:5000"
	if _, ok := untrustedProxyPeer(r, proxy); ok {
		t.Error("a declared proxy was noted")
	}
}

func TestInternalErrorMapsStorageUnavailable(t *testing.T) {
	e := newEnv(t)
	rec := httptest.NewRecorder()
	e.srv.internalError(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/nodes/x/download", nil),
		fmt.Errorf("open blob: %w", fmt.Errorf("%w: s3 down", storage.ErrUnavailable)))
	wantError(t, rec, http.StatusServiceUnavailable, "storage_unavailable")
}

func TestSetupWithS3(t *testing.T) {
	se := newStorageEnv(t, "")
	rec := se.do(http.MethodPost, "/api/v1/setup", s3SetupBody())
	wantStatus(t, rec, http.StatusCreated)
	admin := sessionCookieOf(t, rec)

	for key, want := range map[string]string{
		storage.SettingKind: "s3", storage.SettingS3Endpoint: "http://minio.lan:9000", storage.SettingS3Bucket: "orrby",
		storage.SettingS3Prefix: "main/", storage.SettingS3PathStyle: "true", storage.SettingS3Region: "",
	} {
		if got, err := se.srv.q.GetSetting(t.Context(), key); err != nil || got != want {
			t.Errorf("setting %s = %q, %v; want %q", key, got, err, want)
		}
	}
	if v, err := se.vault.Get(t.Context(), storage.SecretS3SecretKey); err != nil || v.Reveal() != testSecretKey {
		t.Errorf("secret key stored: %v", err)
	}
	if _, st := se.srv.blobs.Current(); st != (storage.Status{Kind: storage.KindS3, State: storage.StateReady}) {
		t.Errorf("storage after setup = %+v", st)
	}
	wantStatus(t, se.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(admin)), http.StatusOK)

	rec = se.do(http.MethodGet, "/api/v1/admin/storage", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if body := rec.Body.String(); strings.Contains(body, testSecretKey) || strings.Contains(body, testAccessKey) {
		t.Fatalf("a key was sent back: %s", body)
	}
	st := decodeInto[adminStorageResponse](t, rec)
	if st.Backend != "s3" || st.State != storage.StateReady || st.S3 == nil || !st.S3.AccessKeySet ||
		!st.S3.SecretKeySet || st.S3.Bucket != "orrby" || !st.S3.PathStyle || st.Vault.Locked || len(st.Vault.Secrets) != 2 ||
		st.DataDir != se.dataDir || st.Vault.KeyPath != se.keyPath {
		t.Errorf("admin storage = %+v %+v", st, st.S3)
	}
}

// Setup cut between the settings and the keys: nothing at all is saved, and
// setup can run again.
func TestSetupWithS3IsAllOrNothing(t *testing.T) {
	se := newStorageEnv(t, "")
	put := se.srv.putSecretTx
	se.srv.putSecretTx = func(ctx context.Context, tx *sql.Tx, name string, v secrets.Value) error {
		if name == storage.SecretS3SecretKey {
			return errors.New("disk full")
		}
		return put(ctx, tx, name, v)
	}
	wantStatus(t, se.do(http.MethodPost, "/api/v1/setup", s3SetupBody()), http.StatusInternalServerError)
	if n := se.count("SELECT COUNT(*) FROM settings WHERE key <> '" + hostCookiesSinceKey + "'"); n != 0 {
		t.Errorf("%d settings left", n)
	}
	if n := se.count(userSecrets); n != 0 {
		t.Errorf("%d secrets left", n)
	}
	if n := se.count("SELECT COUNT(*) FROM users"); n != 0 {
		t.Errorf("%d users left", n)
	}
	if se.srv.SetupCode() == "" {
		t.Error("the setup code was forgotten")
	}
	if _, st := se.srv.blobs.Current(); st.Kind != storage.KindLocal {
		t.Errorf("storage switched to %+v", st)
	}
	se.srv.putSecretTx = put
	wantStatus(t, se.do(http.MethodPost, "/api/v1/setup", s3SetupBody()), http.StatusCreated)
}

func TestTestStorage(t *testing.T) {
	se := newStorageEnv(t, "")
	body := func(endpoint string) map[string]any {
		return map[string]any{"s3": map[string]any{"endpoint": endpoint, "bucket": "orrby",
			"accessKey": testAccessKey, "secretKey": testSecretKey}}
	}
	rec := se.do(http.MethodPost, "/api/v1/setup/test-storage", body("http://minio.lan:9000"))
	wantStatus(t, rec, http.StatusOK)
	resp := decodeInto[testStorageResponse](t, rec)
	if !resp.OK || len(resp.Findings) != 4 || resp.Findings[0].ID != "s3.reach" {
		t.Errorf("response = %+v", resp)
	}
	se.world.fail = true
	resp = decodeInto[testStorageResponse](t, se.do(http.MethodPost, "/api/v1/setup/test-storage", body("http://192.168.1.20:9000")))
	if resp.OK || findingOf(resp.Findings, "s3.credentials").Reason != "signature" {
		t.Errorf("failing keys: %+v", resp)
	}

	// Never contacted: not http(s), link-local, a name that resolves to it.
	before := se.world.calls()
	for _, ep := range []string{"ftp://minio.lan", "file:///etc/passwd", "http://169.254.169.254", "http://[fe80::1]:9000",
		"http://metadata.evil", "http://0.0.0.0:9000"} {
		d := wantError(t, se.do(http.MethodPost, "/api/v1/setup/test-storage", body(ep)), http.StatusUnprocessableEntity, "validation")
		if d.Fields["s3.endpoint"] != auth.FieldInvalid {
			t.Errorf("%s: fields %v", ep, d.Fields)
		}
	}
	if se.world.calls() != before {
		t.Error("a refused endpoint was tested")
	}

	wantError(t, se.do(http.MethodPost, "/api/v1/setup/test-storage", body("http://minio.lan"), withHeader(setupCodeHeader, "")),
		http.StatusForbidden, "setup_code_invalid")
	se.setupAdmin()
	wantError(t, se.do(http.MethodPost, "/api/v1/setup/test-storage", body("http://minio.lan")), http.StatusConflict, "setup_done")
}

func TestStorageTestsAreLimited(t *testing.T) {
	se := newStorageEnv(t, "")
	b := map[string]any{"backend": "local"}
	for i := range storageTestMaxPerIP {
		if rec := se.do(http.MethodPost, "/api/v1/setup/checkup", b); rec.Code != http.StatusOK {
			t.Fatalf("checkup %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	wantError(t, se.do(http.MethodPost, "/api/v1/setup/checkup", b), http.StatusTooManyRequests, "rate_limited")
	// Another client still can.
	wantStatus(t, se.do(http.MethodPost, "/api/v1/setup/checkup", b, withRemote("198.51.100.9:4000")), http.StatusOK)
}

func TestSetupCheckup(t *testing.T) {
	se := newStorageEnv(t, "")
	rep := decodeInto[checkup.Report](t, se.do(http.MethodPost, "/api/v1/setup/checkup", map[string]any{"backend": "local"}))
	if findingOf(rep.Findings, "disk.size").ID == "" || findingOf(rep.Findings, "s3.reach").ID != "" ||
		findingOf(rep.Findings, "data.writable").Status != checkup.OK {
		t.Errorf("local checkup = %+v", rep.Findings)
	}
	rep = decodeInto[checkup.Report](t, se.do(http.MethodPost, "/api/v1/setup/checkup", map[string]any{"backend": "s3",
		"s3": map[string]any{"endpoint": "http://minio.lan:9000", "bucket": "orrby", "accessKey": "a", "secretKey": "b"}}))
	if findingOf(rep.Findings, "s3.bucket").Status != checkup.OK || findingOf(rep.Findings, "disk.size").ID != "" {
		t.Errorf("S3 checkup = %+v", rep.Findings)
	}
	wantError(t, se.do(http.MethodPost, "/api/v1/setup/checkup", map[string]any{"backend": "ftp"}), http.StatusUnprocessableEntity, "validation")
	wantError(t, se.do(http.MethodPost, "/api/v1/setup/checkup", map[string]any{"backend": "s3"}), http.StatusUnprocessableEntity, "validation")
	if se.count("SELECT COUNT(*) FROM settings WHERE key <> '"+hostCookiesSinceKey+"'") != 0 || se.count(userSecrets) != 0 {
		t.Error("the setup checkup saved something")
	}
}

// The vault is locked at start with S3: Orrby starts, files answer 503, the
// admin pages work, a reset then new keys bring the files back without a
// restart.
func TestLockedVaultAtStartWithS3(t *testing.T) {
	se := newStorageEnv(t, "")
	rec := se.do(http.MethodPost, "/api/v1/setup", s3SetupBody())
	wantStatus(t, rec, http.StatusCreated)
	admin := sessionCookieOf(t, rec)
	if err := os.Remove(se.keyPath); err != nil {
		t.Fatal(err)
	}
	se.reopen(t)
	if _, st := se.srv.blobs.Current(); st.State != storage.StateVaultLocked {
		t.Fatalf("state at start = %+v", st)
	}

	wantError(t, se.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(admin)), http.StatusServiceUnavailable, "storage_unavailable")
	wantError(t, se.do(http.MethodGet, "/api/v1/trash", nil, withCookie(admin)), http.StatusServiceUnavailable, "storage_unavailable")
	wantStatus(t, se.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(admin)), http.StatusOK)
	wantStatus(t, se.login("admin", adminPassword, false), http.StatusOK)

	st := decodeInto[adminStorageResponse](t, se.do(http.MethodGet, "/api/v1/admin/storage", nil, withCookie(admin)))
	if st.State != storage.StateVaultLocked || !st.Vault.Locked || st.Vault.Reason != "missing" ||
		len(st.Vault.Secrets) != 2 || st.S3 == nil || st.S3.AccessKeySet {
		t.Errorf("locked storage = %+v %+v", st, st.S3)
	}
	rep := decodeInto[checkup.Report](t, se.do(http.MethodPost, "/api/v1/admin/checkup", nil, withCookie(admin)))
	if f := findingOf(rep.Findings, "s3.keys"); f.Status != checkup.Problem || f.Reason != "vault_locked" {
		t.Errorf("s3.keys = %+v", f)
	}
	if f := findingOf(rep.Findings, "secrets.key"); f.Status != checkup.Problem || f.Reason != "locked" {
		t.Errorf("secrets.key = %+v", f)
	}

	keys := map[string]any{"accessKey": "new-access", "secretKey": "new-secret"}
	wantError(t, se.do(http.MethodPut, "/api/v1/admin/storage/s3/keys", keys, withCookie(admin)), http.StatusConflict, "vault_locked")
	wantError(t, se.do(http.MethodPost, "/api/v1/admin/storage/vault/reset", map[string]any{"confirm": true, "fingerprint": "stale"},
		withCookie(admin)), http.StatusConflict, "vault_changed")
	if n := se.count(userSecrets); n != 2 {
		t.Fatalf("a refused reset erased: %d secrets left", n)
	}

	rec = se.do(http.MethodPost, "/api/v1/admin/storage/vault/reset", map[string]any{"confirm": true, "fingerprint": st.Vault.Fingerprint}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	st = decodeInto[adminStorageResponse](t, rec)
	if st.State != storage.StateKeysMissing || st.Vault.Locked || len(st.Vault.Secrets) != 0 {
		t.Errorf("after reset = %+v", st)
	}
	copies, _ := filepath.Glob(filepath.Join(se.dataDir, "backups", "orrby-before-vault-reset-*.db"))
	if len(copies) != 1 {
		t.Errorf("copies before reset = %v", copies)
	}
	wantError(t, se.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(admin)), http.StatusServiceUnavailable, "storage_unavailable")

	// Wrong keys: tested, refused, nothing saved.
	se.world.fail = true
	resp := decodeInto[s3KeysResponse](t, se.do(http.MethodPut, "/api/v1/admin/storage/s3/keys", keys, withCookie(admin)))
	if resp.Saved || resp.Storage.State != storage.StateKeysMissing || se.count(userSecrets) != 0 {
		t.Errorf("wrong keys: %+v", resp)
	}
	se.world.fail = false
	resp = decodeInto[s3KeysResponse](t, se.do(http.MethodPut, "/api/v1/admin/storage/s3/keys", keys, withCookie(admin)))
	if !resp.Saved || resp.Storage.State != storage.StateReady || !resp.Storage.S3.SecretKeySet {
		t.Errorf("right keys: %+v", resp)
	}
	last := se.world.tested[len(se.world.tested)-1]
	if last.AccessKey.Reveal() != "new-access" || last.Bucket != "orrby" || last.Prefix != "main/" {
		t.Errorf("tested %+v", last)
	}
	wantStatus(t, se.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(admin)), http.StatusOK)
	if v, err := se.vault.Get(t.Context(), storage.SecretS3AccessKey); err != nil || v.Reveal() != "new-access" {
		t.Errorf("stored access key: %v", err)
	}
}

// Reset fails after the copy (the new key cannot be written): nothing is
// erased.
func TestVaultResetFailsAfterTheCopy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes in read-only directories")
	}
	keyDir := t.TempDir()
	se := newStorageEnv(t, filepath.Join(keyDir, "secret.key"))
	rec := se.do(http.MethodPost, "/api/v1/setup", s3SetupBody())
	wantStatus(t, rec, http.StatusCreated)
	admin := sessionCookieOf(t, rec)
	if err := os.Remove(se.keyPath); err != nil {
		t.Fatal(err)
	}
	se.reopen(t)
	if err := os.Chmod(keyDir, 0o500); err != nil { //nolint:gosec // a directory needs its x bit
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(keyDir, 0o700) }) //nolint:gosec // same

	fp := se.vaultFingerprint(t, admin)
	wantError(t, se.do(http.MethodPost, "/api/v1/admin/storage/vault/reset", map[string]any{"confirm": true, "fingerprint": fp},
		withCookie(admin)), http.StatusInternalServerError, "internal")
	if n := se.count(userSecrets); n != 2 {
		t.Errorf("%d secrets left, want 2", n)
	}
	if copies, _ := filepath.Glob(filepath.Join(se.dataDir, "backups", "orrby-before-vault-reset-*.db")); len(copies) != 1 {
		t.Errorf("copies = %v", copies)
	}
	if _, st := se.srv.blobs.Current(); st.State != storage.StateVaultLocked {
		t.Errorf("state = %+v", st)
	}

	// The copy cannot be made: the reset does not run at all.
	if err := os.Chmod(keyDir, 0o700); err != nil { //nolint:gosec // same
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(se.dataDir, "backups-blocker"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	se.srv.dataDir = filepath.Join(se.dataDir, "backups-blocker") // backups/ under a file
	ran := false
	se.srv.resetVault = func(context.Context) error { ran = true; return nil }
	wantError(t, se.do(http.MethodPost, "/api/v1/admin/storage/vault/reset", map[string]any{"confirm": true, "fingerprint": fp},
		withCookie(admin)), http.StatusInternalServerError, "internal")
	if ran {
		t.Error("the reset ran without a copy")
	}
}

// Two admins reset at once: one passes, the other gets 409.
func TestVaultResetTwoAdminsAtOnce(t *testing.T) {
	se := newStorageEnv(t, "")
	rec := se.do(http.MethodPost, "/api/v1/setup", s3SetupBody())
	wantStatus(t, rec, http.StatusCreated)
	first := sessionCookieOf(t, rec)
	se.createUser(first, "second", true)
	second := sessionCookieOf(t, se.login("second", userPassword, false))

	fp := se.vaultFingerprint(t, first)
	codes := make([]int, 2)
	var wg sync.WaitGroup
	for i, c := range []*http.Cookie{first, second} {
		wg.Go(func() {
			codes[i] = se.do(http.MethodPost, "/api/v1/admin/storage/vault/reset",
				map[string]any{"confirm": true, "fingerprint": fp}, withCookie(c)).Code
		})
	}
	wg.Wait()
	ok, conflict := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
			conflict++
		}
	}
	if ok != 1 || conflict != 1 {
		t.Errorf("codes = %v, want one 200 and one 409", codes)
	}
	if copies, _ := filepath.Glob(filepath.Join(se.dataDir, "backups", "orrby-before-vault-reset-*.db")); len(copies) != 1 {
		t.Errorf("copies = %v", copies)
	}
}

func TestStorageAdminRefusals(t *testing.T) {
	se := newStorageEnv(t, "")
	admin := se.setupAdmin() // local storage
	keys := map[string]any{"accessKey": "a", "secretKey": "b"}
	wantError(t, se.do(http.MethodPut, "/api/v1/admin/storage/s3/keys", keys, withCookie(admin)), http.StatusConflict, "backend_locked")
	st := decodeInto[adminStorageResponse](t, se.do(http.MethodGet, "/api/v1/admin/storage", nil, withCookie(admin)))
	if st.Backend != "local" || st.S3 != nil || st.State != storage.StateReady || st.Mode != "managed" {
		t.Errorf("local storage = %+v", st)
	}
	wantError(t, se.do(http.MethodPost, "/api/v1/admin/storage/vault/reset", map[string]any{"fingerprint": "x"}, withCookie(admin)),
		http.StatusUnprocessableEntity, "validation")

	se.createUser(admin, "alex", false)
	user := sessionCookieOf(t, se.login("alex", userPassword, false))
	for _, req := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/storage"}, {http.MethodPost, "/api/v1/admin/checkup"},
		{http.MethodPut, "/api/v1/admin/storage/s3/keys"}, {http.MethodPost, "/api/v1/admin/storage/vault/reset"},
	} {
		wantError(t, se.do(req.method, req.path, keys, withCookie(user)), http.StatusForbidden, "forbidden")
		wantStatus(t, se.do(req.method, req.path, keys), http.StatusUnauthorized)
	}
}

func TestCheckupSeesAnUndeclaredProxy(t *testing.T) {
	se := newStorageEnv(t, "")
	admin := se.setupAdmin()
	rep := decodeInto[checkup.Report](t, se.do(http.MethodPost, "/api/v1/admin/checkup", nil, withCookie(admin)))
	if f := findingOf(rep.Findings, "proxy.trusted"); f.Reason != "direct" {
		t.Errorf("before = %+v", f)
	}
	for range checkup.ProxyMinRequests { // decision of 15/11/2026: named from 20 requests
		se.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(admin), withRemote("172.19.0.2:41000"),
			withHeader("X-Forwarded-For", "203.0.113.5"))
	}
	rep = decodeInto[checkup.Report](t, se.do(http.MethodPost, "/api/v1/admin/checkup", nil, withCookie(admin)))
	if f := findingOf(rep.Findings, "proxy.trusted"); f.Status != checkup.Warning || f.Params["peer"] != "172.19.0.2" {
		t.Errorf("after = %+v", f)
	}
	if f := findingOf(rep.Findings, "secrets.key"); f.Status != checkup.OK || f.Reason != "saved" {
		t.Errorf("secrets.key = %+v", f)
	}
}
