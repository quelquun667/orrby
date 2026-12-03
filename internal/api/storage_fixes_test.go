package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestSetupFinishedBetweenTheChecks is TestSetupConcurrent's race made
// deterministic: a request passed refuseIfSetupDone, then another setup
// finished and cleared the code. The answer is 409 setup_done, not 403
// setup_code_invalid, and nothing is counted as a wrong code.
func TestSetupFinishedBetweenTheChecks(t *testing.T) {
	e := newEnv(t)
	e.srv.clearSetupCode() // setup_done is not written: the other setup's commit is "in flight"
	for range setupCodeMaxPerIP + 1 {
		wantError(t, e.do(http.MethodPost, "/api/v1/setup/verify-code", nil), http.StatusConflict, "setup_done")
	}
}

// vaultFingerprint reads vault.fingerprint as the admin page does.
func (se *storageEnv) vaultFingerprint(t *testing.T, admin *http.Cookie) string {
	t.Helper()
	rec := se.do(http.MethodGet, "/api/v1/admin/storage", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	fp := decodeInto[adminStorageResponse](t, rec).Vault.Fingerprint
	if fp == "" {
		t.Fatal("no vault fingerprint")
	}
	return fp
}

// setupS3 runs setup with S3 and returns the admin's session.
func (se *storageEnv) setupS3(t *testing.T) *http.Cookie {
	t.Helper()
	rec := se.do(http.MethodPost, "/api/v1/setup", s3SetupBody())
	wantStatus(t, rec, http.StatusCreated)
	return sessionCookieOf(t, rec)
}

func (se *storageEnv) wantNothingCreated(t *testing.T) {
	t.Helper()
	for _, q := range []string{"SELECT COUNT(*) FROM users", "SELECT COUNT(*) FROM settings WHERE key <> '" + hostCookiesSinceKey + "'", userSecrets} {
		if n := se.count(q); n != 0 {
			t.Errorf("%s = %d, want 0", q, n)
		}
	}
	if se.srv.SetupCode() == "" {
		t.Error("the setup code was forgotten")
	}
}

// Decision 1: S3 is final, so setup does not start on an S3 that fails.
func TestSetupWithS3RefusedWhenTheTestFails(t *testing.T) {
	se := newStorageEnv(t, "")
	se.world.fail = true
	wantError(t, se.do(http.MethodPost, "/api/v1/setup", s3SetupBody()), http.StatusUnprocessableEntity, "storage_test_failed")
	body := decodeInto[struct {
		Error struct {
			Code     string            `json:"code"`
			Findings []checkup.Finding `json:"findings"`
		} `json:"error"`
	}](t, se.do(http.MethodPost, "/api/v1/setup", s3SetupBody()))
	if f := findingOf(body.Error.Findings, "s3.credentials"); f.Status != checkup.Problem || f.Reason != "signature" {
		t.Errorf("findings = %+v", body.Error.Findings)
	}
	se.wantNothingCreated(t)
	if _, st := se.srv.blobs.Current(); st.Kind != storage.KindLocal {
		t.Errorf("storage switched to %+v", st)
	}
	se.world.fail = false
	se.setupS3(t)
}

func TestSetupStorageTestFailed(t *testing.T) {
	if setupStorageTestFailed([]checkup.Finding{{ID: "disk.free", Status: checkup.Problem}, {ID: "s3.clock", Status: checkup.Warning}}) {
		t.Error("a problem outside S3, or an S3 warning, blocked setup")
	}
	if !setupStorageTestFailed([]checkup.Finding{{ID: "s3.reach", Status: checkup.OK}, {ID: "s3.bucket", Status: checkup.Problem}}) {
		t.Error("an S3 problem did not block setup")
	}
}

// M27: POST /setup checks the endpoint's addresses like the storage test.
func TestSetupWithS3RefusesABlockedEndpoint(t *testing.T) {
	se := newStorageEnv(t, "")
	for _, ep := range []string{"http://169.254.169.254", "http://metadata.evil:9000"} {
		b := s3SetupBody()
		b["storage"].(map[string]any)["s3"].(map[string]any)["endpoint"] = ep
		d := wantError(t, se.do(http.MethodPost, "/api/v1/setup", b), http.StatusUnprocessableEntity, "validation")
		if d.Fields["storage.s3.endpoint"] != "invalid" {
			t.Errorf("%s: fields %v", ep, d.Fields)
		}
	}
	if se.world.calls() != 0 {
		t.Error("a blocked endpoint was tested")
	}
	se.wantNothingCreated(t)
}

// M09: the setup checkup needs the setup code.
func TestSetupCheckupNeedsTheCode(t *testing.T) {
	se := newStorageEnv(t, "")
	wantError(t, se.do(http.MethodPost, "/api/v1/setup/checkup", map[string]any{"backend": "local"}, withHeader(setupCodeHeader, "")),
		http.StatusForbidden, "setup_code_invalid")
	wantError(t, se.do(http.MethodPost, "/api/v1/setup/checkup", map[string]any{"backend": "local"}, withHeader(setupCodeHeader, "AAAA-BBBB-CCCC")),
		http.StatusForbidden, "setup_code_invalid")
}

// M10, M12, M13: test-storage, the admin checkup and the keys count per
// client.
func TestEveryStorageTestRouteIsLimited(t *testing.T) {
	se := newStorageEnv(t, "")
	s3 := map[string]any{"s3": map[string]any{"endpoint": "http://minio.lan:9000", "bucket": "orrby", "accessKey": "a", "secretKey": "b"}}
	for range storageTestMaxPerIP {
		wantStatus(t, se.do(http.MethodPost, "/api/v1/setup/test-storage", s3), http.StatusOK)
	}
	wantError(t, se.do(http.MethodPost, "/api/v1/setup/test-storage", s3), http.StatusTooManyRequests, "rate_limited")

	// Setup with S3 counts too: start again from zero around it.
	se.srv.storageTestByIP = auth.NewLimiter(storageTestMaxPerIP, setupWindow, limiterMaxKeys)
	admin := se.setupS3(t)
	se.srv.storageTestByIP = auth.NewLimiter(storageTestMaxPerIP, setupWindow, limiterMaxKeys)
	keys := map[string]any{"accessKey": "new-access", "secretKey": "new-secret"}
	for range storageTestMaxPerIP / 2 {
		wantStatus(t, se.do(http.MethodPost, "/api/v1/admin/checkup", nil, withCookie(admin)), http.StatusOK)
		wantStatus(t, se.do(http.MethodPut, "/api/v1/admin/storage/s3/keys", keys, withCookie(admin)), http.StatusOK)
	}
	wantError(t, se.do(http.MethodPost, "/api/v1/admin/checkup", nil, withCookie(admin)), http.StatusTooManyRequests, "rate_limited")
	wantError(t, se.do(http.MethodPut, "/api/v1/admin/storage/s3/keys", keys, withCookie(admin)), http.StatusTooManyRequests, "rate_limited")
}

// Decision 4: storageTestMaxRunning tests at once for the whole server.
func TestStorageTestsShareFourSlots(t *testing.T) {
	se := newStorageEnv(t, "")
	admin := se.setupS3(t)
	for range storageTestMaxRunning {
		se.srv.storageTestSlots <- struct{}{}
	}
	rec := se.do(http.MethodPost, "/api/v1/admin/checkup", nil, withCookie(admin), withRemote("198.51.100.30:1000"))
	wantError(t, rec, http.StatusServiceUnavailable, "busy")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	keys := map[string]any{"accessKey": "new-access", "secretKey": "new-secret"}
	wantError(t, se.do(http.MethodPut, "/api/v1/admin/storage/s3/keys", keys, withCookie(admin)), http.StatusServiceUnavailable, "busy")
	<-se.srv.storageTestSlots
	wantStatus(t, se.do(http.MethodPost, "/api/v1/admin/checkup", nil, withCookie(admin)), http.StatusOK)
	if n := len(se.srv.storageTestSlots); n != storageTestMaxRunning-1 {
		t.Errorf("%d slots taken after the checkup, want %d: a slot was not given back", n, storageTestMaxRunning-1)
	}
	// A busy answer gives the client's count back: past the client's limit
	// of busy answers, its next checkup still runs.
	se.srv.storageTestSlots <- struct{}{}
	busy := withRemote("198.51.100.30:1000")
	for range storageTestMaxPerIP {
		wantError(t, se.do(http.MethodPost, "/api/v1/admin/checkup", nil, withCookie(admin), busy), http.StatusServiceUnavailable, "busy")
	}
	<-se.srv.storageTestSlots
	wantStatus(t, se.do(http.MethodPost, "/api/v1/admin/checkup", nil, withCookie(admin), busy), http.StatusOK)
}

// Decision 3: the S3 test runs without storageMu, and the keys are saved
// only if the settings did not change meanwhile.
func TestS3KeysTestedWithoutTheLock(t *testing.T) {
	se := newStorageEnv(t, "")
	admin := se.setupS3(t)
	keys := map[string]any{"accessKey": "new-access", "secretKey": "new-secret"}
	locked := false
	se.srv.checker.TestS3 = func(ctx context.Context, cfg storage.S3Config) storage.S3TestReport {
		if se.srv.storageMu.TryLock() {
			se.srv.storageMu.Unlock()
		} else {
			locked = true
		}
		return se.world.testS3(ctx, cfg)
	}
	resp := decodeInto[s3KeysResponse](t, se.do(http.MethodPut, "/api/v1/admin/storage/s3/keys", keys, withCookie(admin)))
	if locked || !resp.Saved {
		t.Errorf("storageMu held during the test: %v, saved %v", locked, resp.Saved)
	}

	se.srv.checker.TestS3 = func(ctx context.Context, cfg storage.S3Config) storage.S3TestReport {
		se.exec("UPDATE settings SET value = 'other' WHERE key = ?", storage.SettingS3Bucket)
		return se.world.testS3(ctx, cfg)
	}
	wantError(t, se.do(http.MethodPut, "/api/v1/admin/storage/s3/keys", map[string]any{"accessKey": "third", "secretKey": "third"},
		withCookie(admin)), http.StatusConflict, "storage_changed")
	if v, err := se.vault.Get(t.Context(), storage.SecretS3AccessKey); err != nil || v.Reveal() != "new-access" {
		t.Errorf("keys saved for settings that changed: %v", err)
	}
	if !sameS3Settings(storage.S3Config{Bucket: "a", Prefix: "p/"}, storage.S3Config{Bucket: "a", Prefix: "p/"}) ||
		sameS3Settings(storage.S3Config{Bucket: "a"}, storage.S3Config{Bucket: "a", PathStyle: true}) {
		t.Error("sameS3Settings")
	}
}

// Decision 3: the store locks while the keys are tested (secret.key lost,
// Orrby restarted elsewhere on the same base): saving checks it again under
// storageMu and answers vault_locked.
func TestS3KeysRefusedWhenTheVaultLocksDuringTheTest(t *testing.T) {
	se := newStorageEnv(t, "")
	admin := se.setupS3(t)
	se.srv.checker.TestS3 = func(ctx context.Context, cfg storage.S3Config) storage.S3TestReport {
		locked, err := secrets.Open(ctx, se.db, slog.New(slog.DiscardHandler), filepath.Join(t.TempDir(), "missing.key"))
		if err != nil || !locked.Locked() {
			t.Fatalf("a store without its key: %v, locked %v", err, locked != nil && locked.Locked())
		}
		se.srv.secrets = locked
		return se.world.testS3(ctx, cfg)
	}
	wantError(t, se.do(http.MethodPut, "/api/v1/admin/storage/s3/keys", map[string]any{"accessKey": "new-access", "secretKey": "new-secret"},
		withCookie(admin)), http.StatusConflict, "vault_locked")
	if v, err := se.vault.Get(t.Context(), storage.SecretS3AccessKey); err != nil || v.Reveal() != testAccessKey {
		t.Errorf("keys saved into a locked store: %v", err)
	}
}

// Decision 5: the fingerprint changes when the keys are replaced (same
// number of secrets); an open, empty store is not reset; three copies kept.
func TestVaultResetFingerprintAndCopies(t *testing.T) {
	se := newStorageEnv(t, "")
	admin := se.setupS3(t)
	before := se.vaultFingerprint(t, admin)
	keys := map[string]any{"accessKey": "new-access", "secretKey": "new-secret"}
	wantStatus(t, se.do(http.MethodPut, "/api/v1/admin/storage/s3/keys", keys, withCookie(admin)), http.StatusOK)
	if se.vaultFingerprint(t, admin) == before {
		t.Fatal("keys replaced, same fingerprint")
	}
	wantError(t, se.do(http.MethodPost, "/api/v1/admin/storage/vault/reset", map[string]any{"confirm": true, "fingerprint": before},
		withCookie(admin)), http.StatusConflict, "vault_changed")
	wantError(t, se.do(http.MethodPost, "/api/v1/admin/storage/vault/reset", map[string]any{"confirm": true},
		withCookie(admin)), http.StatusUnprocessableEntity, "validation")

	backups := filepath.Join(se.dataDir, "backups")
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	old := []string{"orrby-before-vault-reset-20200101T000000Z.db", "orrby-before-vault-reset-20200102T000000Z.db",
		"orrby-before-vault-reset-20200103T000000Z.db", "orrby-before-vault-reset-20200103T000000Z-2.db"}
	for _, name := range append(old, "orrby-1-to-2-20200101T000000Z.db", "orrby-before-other-20200101T000000Z.db") {
		if err := os.WriteFile(filepath.Join(backups, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fp := se.vaultFingerprint(t, admin)
	wantStatus(t, se.do(http.MethodPost, "/api/v1/admin/storage/vault/reset", map[string]any{"confirm": true, "fingerprint": fp},
		withCookie(admin)), http.StatusOK)
	copies, _ := filepath.Glob(filepath.Join(backups, "orrby-before-vault-reset-*.db"))
	if len(copies) != keepVaultResetCopies {
		t.Errorf("copies = %v, want %d", copies, keepVaultResetCopies)
	}
	for _, keep := range []string{old[2], old[3], "orrby-1-to-2-20200101T000000Z.db", "orrby-before-other-20200101T000000Z.db"} {
		if _, err := os.Stat(filepath.Join(backups, keep)); err != nil {
			t.Errorf("%s removed: %v", keep, err)
		}
	}

	// Open and empty now: the same request again is refused, no new copy.
	empty := se.vaultFingerprint(t, admin)
	for range 2 {
		wantError(t, se.do(http.MethodPost, "/api/v1/admin/storage/vault/reset", map[string]any{"confirm": true, "fingerprint": empty},
			withCookie(admin)), http.StatusConflict, "vault_not_locked")
	}
	if again, _ := filepath.Glob(filepath.Join(backups, "orrby-before-vault-reset-*.db")); len(again) != len(copies) {
		t.Errorf("copies after refused resets = %v", again)
	}
	if ae := resetRefusal(vaultResetRequest{Confirm: true, Fingerprint: vaultFingerprint(nil, nil)},
		vaultJSON{Locked: true, Fingerprint: vaultFingerprint(nil, nil)}); ae != nil {
		t.Errorf("a locked, empty store must be resettable: %v", ae)
	}
}

// M26: a storage that cannot be built leaves the state misconfigured.
func TestS3BuildFailureIsMisconfigured(t *testing.T) {
	se := newStorageEnv(t, "")
	se.srv.newS3 = func(storage.S3Config) (storage.Storage, error) { return nil, os.ErrInvalid }
	admin := se.setupS3(t)
	if _, st := se.srv.blobs.Current(); st != (storage.Status{Kind: storage.KindS3, State: storage.StateMisconfigured}) {
		t.Errorf("state = %+v", st)
	}
	wantError(t, se.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(admin)), http.StatusServiceUnavailable, "storage_unavailable")
}

// Decision 6: the wizard's checkup with S3 reminds to back secret.key up.
func TestSetupCheckupWithS3RemindsTheKey(t *testing.T) {
	se := newStorageEnv(t, "")
	rep := decodeInto[checkup.Report](t, se.do(http.MethodPost, "/api/v1/setup/checkup", map[string]any{"backend": "s3",
		"s3": map[string]any{"endpoint": "http://minio.lan:9000", "bucket": "orrby", "accessKey": "a", "secretKey": "b"}}))
	if f := findingOf(rep.Findings, "secrets.key"); f.Status != checkup.OK || f.Params["remind"] != "backup" {
		t.Errorf("secrets.key = %+v", f)
	}
}

// Decision 2: a peer is named only past checkup.ProxyMinRequests requests.
func TestProxyPeerNeedsTwentyRequests(t *testing.T) {
	se := newStorageEnv(t, "")
	admin := se.setupAdmin()
	for range checkup.ProxyMinRequests - 1 {
		se.do(http.MethodGet, "/api/v1/setup/status", nil, withRemote("203.0.113.66:1234"), withHeader("X-Forwarded-For", "10.0.0.1"))
	}
	rep := decodeInto[checkup.Report](t, se.do(http.MethodPost, "/api/v1/admin/checkup", nil, withCookie(admin)))
	if f := findingOf(rep.Findings, "proxy.trusted"); f.Status != checkup.OK {
		t.Errorf("19 forged requests named a proxy: %+v", f)
	}
	se.do(http.MethodGet, "/api/v1/setup/status", nil, withRemote("203.0.113.66:1234"), withHeader("X-Real-Ip", "10.0.0.1"))
	rep = decodeInto[checkup.Report](t, se.do(http.MethodPost, "/api/v1/admin/checkup", nil, withCookie(admin)))
	f := findingOf(rep.Findings, "proxy.trusted")
	if f.Status != checkup.Warning || f.Params["peer"] != "203.0.113.66" || f.Params["requests"] != float64(checkup.ProxyMinRequests) ||
		f.Params["lastSeen"] == nil {
		t.Errorf("proxy.trusted = %+v", f)
	}
}

func TestProxyPeersKeepsTheRealProxy(t *testing.T) {
	var p proxyPeers
	t0 := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	for i := range 50 {
		p.note("172.19.0.2", t0.Add(time.Duration(i)*time.Second))
	}
	for i := range proxyPeersMax * 3 { // a flood of new addresses, a few requests each
		addr := fmt.Sprintf("2001:db8::%x", i)
		p.note(addr, t0)
		p.note(addr, t0)
	}
	if top := p.top(); top.Addr != "172.19.0.2" || top.Requests != 50 || !top.LastSeen.Equal(t0.Add(49*time.Second)) {
		t.Errorf("top = %+v", top)
	}
	if n := len(p.peers); n > proxyPeersMax {
		t.Errorf("%d peers tracked, max %d", n, proxyPeersMax)
	}
	var empty proxyPeers
	if top := empty.top(); top.Addr != "" {
		t.Errorf("empty top = %+v", top)
	}
}
