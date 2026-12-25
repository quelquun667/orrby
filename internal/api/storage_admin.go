package api

// Phase 3: the storage step of the setup wizard, the checkup and
// Administration > Storage. The types are the contract
// web/src/lib/api/types.ts mirrors.
//
// Routes (all JSON; setup routes need X-Setup-Code and answer 409
// setup_done once setup ran, like the other setup routes):
//
//	POST /setup/test-storage    testStorageRequest -> 200 testStorageResponse
//	POST /setup/checkup         setupCheckupRequest -> 200 checkup.Report
//	POST /admin/checkup         (no body) -> 200 checkup.Report
//	GET  /admin/storage         -> 200 adminStorageResponse
//	PUT  /admin/storage/s3/keys s3KeysRequest -> 200 s3KeysResponse
//	POST /admin/storage/vault/reset vaultResetRequest -> 200 adminStorageResponse
//
// Errors added by phase 3:
//   - validation (422), fields s3.endpoint, s3.region, s3.bucket, s3.prefix,
//     s3.accessKey, s3.secretKey (setup and test-storage: the same names
//     under storage. for POST /setup), accessKey, secretKey (keys);
//   - rate_limited (429): test-storage, both checkups, the keys and POST
//     /setup with S3 make network calls, so they are counted per client:
//     storageTestMaxPerIP per setupWindow;
//   - busy (503, Retry-After): storageTestMaxRunning S3 tests or checkups
//     already run, for the whole server;
//   - storage_test_failed (422, POST /setup with S3): the S3 test found a
//     problem; error.findings lists the S3 findings and nothing was created;
//   - vault_locked (409): PUT /admin/storage/s3/keys while the secrets store
//     is locked (reset it first);
//   - vault_changed (409): the reset's fingerprint is not the store's now
//     (the page is stale: read it again);
//   - vault_not_locked (409): a reset of a store that is open and empty
//     (nothing to erase, nothing to unlock);
//   - storage_changed (409): the S3 settings changed while new keys were
//     being tested (read the page again);
//   - backend_locked (409): keys sent while the storage is local (no switch
//     local <-> S3 after setup in v0.1);
//   - storage_unavailable (503): a file route while the storage cannot serve
//     (S3 down, keys unreadable); Retry-After is not set.
//
// The S3 keys are never sent back: the API says only whether each is stored.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/netguard"

	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/setup"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
)

// storageTestMaxPerIP bounds the S3 tests and checkups per client and
// setupWindow: each one may open connections to any host the caller names.
const storageTestMaxPerIP = 30

// storageTestMaxRunning bounds the S3 tests and checkups running at once for
// the whole server: each holds connections for up to storageTestTimeout, and
// the per-client limit alone lets many clients run theirs together.
const storageTestMaxRunning = 4

// keepVaultResetCopies is how many database copies taken before a vault
// reset stay in <data dir>/backups.
const keepVaultResetCopies = 3

// s3Input is the S3 part of a setup request or a storage test: every field
// but the keys becomes a setting (storage.Setting*), the keys go to the
// secrets store (storage.SecretS3*).
type s3Input struct {
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix"`
	PathStyle bool   `json:"pathStyle"`
	AccessKey string `json:"accessKey"`
	SecretKey string `json:"secretKey"`
}

// config returns the storage config, prefix normalized; Validate it next.
func (in s3Input) config() storage.S3Config {
	return storage.S3Config{
		Endpoint: in.Endpoint, Region: in.Region, Bucket: in.Bucket,
		Prefix: storage.NormalizePrefix(in.Prefix), PathStyle: in.PathStyle,
		AccessKey: secrets.NewValue(in.AccessKey), SecretKey: secrets.NewValue(in.SecretKey),
	}
}

// testStorageRequest is POST /setup/test-storage: values not saved yet.
type testStorageRequest struct {
	S3 s3Input `json:"s3"`
}

// testStorageResponse answers a storage test, 200 whatever the outcome: ok
// is true when no finding is a problem. findings are checkup.S3Findings, in
// step order (s3.reach ... s3.delete).
type testStorageResponse struct {
	OK       bool              `json:"ok"`
	Findings []checkup.Finding `json:"findings"`
}

// setupCheckupRequest is POST /setup/checkup: the storage the wizard is
// about to save (the recap step runs the checkup before POST /setup).
type setupCheckupRequest struct {
	Backend string   `json:"backend"` // storage.KindLocal or storage.KindS3
	S3      *s3Input `json:"s3,omitempty"`
	// Mounts are the folders the wizard is about to mount.
	Mounts []setupCheckupMount `json:"mounts,omitempty"`
}

// setupCheckupMount is one folder of setupCheckupRequest.mounts.
type setupCheckupMount struct {
	Path     string `json:"path"`
	ReadOnly bool   `json:"readOnly"`
}

// maxCheckedMounts bounds the folders one wizard checkup probes (each probe
// lists up to 2,000 folders looking for the data folder).
const maxCheckedMounts = 64

// plannedMounts probes the folders the wizard is about to mount: the path
// rules first (setup.ResolveMount, as POST /setup judges them), then the
// disk (space.ProbeMount). Finding ids use each folder's place, from 1.
func (s *Server) plannedMounts(ctx context.Context, list []setupCheckupMount) []checkup.MountInput {
	out := make([]checkup.MountInput, 0, len(list))
	for i, m := range list {
		n := int64(i + 1)
		in := checkup.MountInput{SpaceID: n, Name: filepath.Base(m.Path), ReadOnly: m.ReadOnly, Planned: true, Path: m.Path}
		if _, reason := setup.ResolveMount(m.Path, s.mountsDir, s.dataDir); reason != "" {
			in.Probe.Root = reason
		} else {
			in.Probe = space.ProbeMount(ctx, space.MountConfig{SpaceID: n, Root: m.Path,
				MountsDir: s.mountsDir, DataDir: s.dataDir, ReadOnly: m.ReadOnly})
		}
		out = append(out, in)
	}
	return out
}

// adminS3JSON is the saved S3 config, without the keys.
type adminS3JSON struct {
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix"`
	PathStyle bool   `json:"pathStyle"`
	// AccessKeySet and SecretKeySet say whether each key is in the store
	// ("•••• saved · Replace"); false while the store is locked.
	AccessKeySet bool `json:"accessKeySet"`
	SecretKeySet bool `json:"secretKeySet"`
}

// vaultEntryJSON is one stored secret, without its value.
type vaultEntryJSON struct {
	Name      string    `json:"name"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// vaultJSON is the secrets store's state, for the "Vault locked" banner and
// the reset dialog, which says exactly what a reset erases.
type vaultJSON struct {
	Locked bool `json:"locked"`
	// Reason is secrets.LockReason ("missing", "unreadable", "invalid",
	// "not_regular", "wrong_key"), "" when unlocked.
	Reason string `json:"reason"`
	// KeyPath is where secret.key is (to back it up, or to put it back).
	KeyPath string           `json:"keyPath"`
	Secrets []vaultEntryJSON `json:"secrets"`
	// Fingerprint stands for the names and dates of Secrets: the reset
	// sends it back, and is refused when the store changed since.
	Fingerprint string `json:"fingerprint"`
}

// adminStorageResponse is GET /admin/storage. Mounted spaces join it in
// phase 3bis (a "mounts" list). Since 1.10.0 the storage moves after setup
// (local to S3, back, or to another S3): Move and Old are the last move and
// the old storage kept, as GET /admin/storage/move answers them.
type adminStorageResponse struct {
	Move    *storageMoveJSON `json:"move"`
	Old     *oldStorageJSON  `json:"old"`
	Backend string           `json:"backend"` // storage.KindLocal or storage.KindS3
	Mode    string           `json:"mode"`    // managed, mounted or both (setup's choice)
	State   storage.State    `json:"state"`
	// DataDir is ORRBY_DATA_DIR; with local storage the files are in
	// DataDir/files.
	DataDir string       `json:"dataDir"`
	S3      *adminS3JSON `json:"s3,omitempty"` // only with S3
	Vault   vaultJSON    `json:"vault"`
	// Mounts are the mounted spaces; AvailableMounts the folders under
	// ORRBY_MOUNTS_DIR, each with its problem or the space using it
	// (phase 3bis, builder B fills them).
	Mounts          []adminMountJSON     `json:"mounts"`
	AvailableMounts []availableMountJSON `json:"availableMounts"`
	// OrphanSweep is the last sweep of the objects nothing names
	// (orphans.go); absent until the first one, an hour after the start.
	OrphanSweep *orphanSweepJSON `json:"orphanSweep,omitempty"`
	// Encryption is the encryption of the files in the S3 bucket (1.12.0);
	// null on the local disk.
	Encryption *filesEncryptionJSON `json:"encryption"`
}

// s3KeysRequest is PUT /admin/storage/s3/keys: both keys, always together.
type s3KeysRequest struct {
	AccessKey string `json:"accessKey"`
	SecretKey string `json:"secretKey"`
}

// s3KeysResponse: the new keys are tested with the saved settings first;
// they are saved (and the storage rebuilt without a restart) only when no
// finding is a problem. 200 either way; saved says which.
type s3KeysResponse struct {
	Saved    bool                 `json:"saved"`
	Findings []checkup.Finding    `json:"findings"`
	Storage  adminStorageResponse `json:"storage"`
}

// vaultResetRequest is POST /admin/storage/vault/reset. confirm must be true
// and fingerprint the vault.fingerprint of the page that listed the secrets
// (vault.secrets); the reset erases every secret (secrets.Reset), after
// which S3 needs its keys again (state keys_missing). While files are
// encrypted (state other than off), recoveryKey must be the recovery key
// of the files key, which the reset keeps (R8): 409 files_encrypted
// without it, 422 validation (fields.recoveryKey invalid or other_key)
// for a wrong one, nothing erased.
type vaultResetRequest struct {
	Confirm     bool   `json:"confirm"`
	Fingerprint string `json:"fingerprint"`
	RecoveryKey string `json:"recoveryKey,omitempty"` //nolint:gosec // G117: the recovery key, never logged
}

// errFilesEncrypted refuses a vault reset that would lose the files key.
var errFilesEncrypted = &apiError{status: http.StatusConflict, code: "files_encrypted",
	message: "Files are encrypted: give the recovery key, or the reset would make them unreadable."}

// filesKeyResetRefusal words a refusal of judgeFilesKeyReset; nil for
// another error.
func filesKeyResetRefusal(err error) *apiError {
	switch {
	case errors.Is(err, ErrFilesEncrypted):
		return errFilesEncrypted
	case errors.Is(err, ErrRecoveryKeyInvalid):
		return &apiError{status: http.StatusUnprocessableEntity, code: "validation",
			message: "This is not a recovery key, or it is mistyped.", fields: map[string]string{"recoveryKey": "invalid"}}
	case errors.Is(err, ErrRecoveryKeyMismatch):
		return &apiError{status: http.StatusUnprocessableEntity, code: "validation",
			message: "This recovery key is not the files key in use.", fields: map[string]string{"recoveryKey": "other_key"}}
	}
	return nil
}

// limitStorageTest answers 429 and returns false past storageTestMaxPerIP
// tests and checkups from one client. A request that then finds every slot
// taken gets its count back (see beginStorageTest).
func (s *Server) limitStorageTest(w http.ResponseWriter, r *http.Request) (*auth.Attempt, bool) {
	attempt, ok, wait := s.storageTestByIP.Take(limitIP(s.clientIP(r)))
	if !ok {
		writeRateLimited(w, wait)
		return nil, false
	}
	return attempt, true
}

// beginStorageTest counts an S3 test or checkup for its client, then takes
// one of the storageTestMaxRunning slots: 429 past the client's limit, 503
// busy (Retry-After) when every slot is taken. It holds no lock. On success
// the caller runs its test, then calls release.
func (s *Server) beginStorageTest(w http.ResponseWriter, r *http.Request) (release func(), ok bool) {
	attempt, ok := s.limitStorageTest(w, r)
	if !ok {
		return nil, false
	}
	select {
	case s.storageTestSlots <- struct{}{}:
		return func() { <-s.storageTestSlots }, true
	default:
		attempt.Undo()
		writeBusy(w)
		return nil, false
	}
}

// storageTestTimeout bounds one S3 test or checkup run by a request.
const storageTestTimeout = 60 * time.Second

var (
	errVaultLocked = &apiError{status: http.StatusConflict, code: "vault_locked",
		message: "The secrets store is locked: reset it before entering the keys again."}
	errVaultChanged = &apiError{status: http.StatusConflict, code: "vault_changed",
		message: "The stored secrets changed since the page was loaded: read it again."}
	errVaultNotLocked = &apiError{status: http.StatusConflict, code: "vault_not_locked",
		message: "The secrets store is open and empty: there is nothing to reset."}
	errStorageChanged = &apiError{status: http.StatusConflict, code: "storage_changed",
		message: "The S3 settings changed while the keys were tested: read the page again."}
	errBackendLocked = &apiError{status: http.StatusConflict, code: "backend_locked",
		message: "This instance keeps its files on the local disk: S3 keys do not apply."}
)

func writeStorageUnavailable(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "storage_unavailable",
		"The storage cannot serve files now. An administrator can repair it in Administration > Storage.")
}

// storageServes reports whether file routes may run with the storage in st:
// only a built storage serves (an S3 that is down still answers 503 on its
// own calls, see internalError).
func storageServes(st storage.Status) bool { return st.State == storage.StateReady }

// requireStorage answers 503 storage_unavailable on the file routes while
// the storage cannot serve (vault locked, keys missing). Login, the admin
// pages and the checkup do not go through it.
func (s *Server) requireStorage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, st := s.blobs.Current(); !storageServes(st) {
			writeStorageUnavailable(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// keysRefusal decides whether new S3 keys may be saved: only when the
// instance stores on S3 (no switch local <-> S3 in v0.1) and the secrets
// store can be written.
func keysRefusal(backend string, vaultLocked bool) *apiError {
	switch {
	case backend != storage.KindS3:
		return errBackendLocked
	case vaultLocked:
		return errVaultLocked
	}
	return nil
}

// resetRefusal decides whether a vault reset may run on the store as it is
// now (v): confirmed, for the secrets the dialog listed (the fingerprint of
// their names and dates, not their number: another admin may have replaced
// the keys since), and on a store that needs it (locked, or holding
// secrets). Two admins resetting at once: the second one's fingerprint is
// stale, or the store is open and empty, so it is refused; a reset sent
// twice is refused the second time and takes no second copy.
func resetRefusal(req vaultResetRequest, v vaultJSON) *apiError {
	switch {
	case !req.Confirm:
		return &apiError{status: http.StatusUnprocessableEntity, code: "validation",
			message: "Confirm the reset.", fields: map[string]string{"confirm": auth.FieldRequired}}
	case req.Fingerprint == "":
		return &apiError{status: http.StatusUnprocessableEntity, code: "validation",
			message: "Send the page's vault fingerprint.", fields: map[string]string{"fingerprint": auth.FieldRequired}}
	case req.Fingerprint != v.Fingerprint:
		return errVaultChanged
	case !v.Locked && len(v.Secrets) == 0:
		return errVaultNotLocked
	}
	return nil
}

// vaultFingerprint stands for a list of secrets: the names and dates, in
// name order, and the digest of each encrypted value (versions, by name):
// the dates have a one-second grain (secrets.Entry), and keys replaced twice
// in that second must still change it.
func vaultFingerprint(entries []vaultEntryJSON, versions map[string][32]byte) string {
	sorted := slices.Clone(entries)
	slices.SortFunc(sorted, func(a, b vaultEntryJSON) int { return strings.Compare(a.Name, b.Name) })
	h := sha256.New()
	for _, e := range sorted {
		ver := versions[e.Name]
		_, _ = h.Write([]byte(e.Name + "\x00" + strconv.FormatInt(e.UpdatedAt.UnixNano(), 10) + "\x00" +
			hex.EncodeToString(ver[:]) + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// sameS3Settings reports whether two configs name the same place in S3
// (the keys aside).
func sameS3Settings(a, b storage.S3Config) bool {
	return a.Endpoint == b.Endpoint && a.Region == b.Region && a.Bucket == b.Bucket &&
		a.Prefix == b.Prefix && a.PathStyle == b.PathStyle
}

// setupStorageTestFailed reports whether the S3 test of POST /setup found a
// problem: an s3.* finding with status problem. S3 cannot be changed after
// setup (v0.1), so setup refuses to start on one that does not work; the
// other checkup findings do not block it.
func setupStorageTestFailed(findings []checkup.Finding) bool {
	for _, f := range findings {
		if strings.HasPrefix(f.ID, "s3.") && f.Status == checkup.Problem {
			return true
		}
	}
	return false
}

// noProblem reports whether no finding is a problem.
func noProblem(findings []checkup.Finding) bool {
	for _, f := range findings {
		if f.Status == checkup.Problem {
			return false
		}
	}
	return true
}

// blockedAddr reports the addresses an S3 endpoint must never resolve to
// (netguard.Blocked: link-local and cloud metadata addresses, NAT64 to them,
// unspecified and multicast). Private and loopback addresses are allowed: a
// MinIO on the local network or on the same host is a normal setup.
func blockedAddr(a netip.Addr) bool { return netguard.Blocked(a) }

// endpointAllowed resolves the endpoint's host and reports false when one
// of its addresses is blocked, so the form says why at once (422). It is
// not the protection itself: the S3 transport checks the address of every
// connection (netguard.Control), since a name may resolve elsewhere later
// (DNS rebinding, a record changed after setup). A name that does not
// resolve is therefore allowed: the test then reports dns, and if the name
// later resolves to a blocked address, the connection is refused.
func (s *Server) endpointAllowed(ctx context.Context, endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if a, err := netip.ParseAddr(host); err == nil {
		return !blockedAddr(a)
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := s.lookupIP(lctx, host)
	if err != nil {
		return true
	}
	for _, a := range addrs {
		if blockedAddr(a) {
			return false
		}
	}
	return true
}

// s3Config validates an S3 input and returns its config, or the field
// errors named prefix + field ("s3.bucket", "storage.s3.bucket").
// It applies Validate alone: the rule for a bucket saved before 1.10.0 (a
// restore reads the archives where an older copy put them).
func (s *Server) s3Config(ctx context.Context, in *s3Input, prefix string) (storage.S3Config, map[string]string) {
	return s.checkS3Config(ctx, in, prefix, storage.S3Config.Validate)
}

// newS3Config is s3Config for a backup copy's bucket typed now
// (storage.S3Config.ValidateNew).
func (s *Server) newS3Config(ctx context.Context, in *s3Input, prefix string) (storage.S3Config, map[string]string) {
	return s.checkS3Config(ctx, in, prefix, storage.S3Config.ValidateNew)
}

// newStorageS3Config is s3Config for the bucket that will keep the files,
// typed now: the setup's storage or a move's target
// (storage.S3Config.ValidateNewStorage). An installation saved before with
// a prefix this refuses keeps starting: NewS3 applies Validate alone.
func (s *Server) newStorageS3Config(ctx context.Context, in *s3Input, prefix string) (storage.S3Config, map[string]string) {
	return s.checkS3Config(ctx, in, prefix, storage.S3Config.ValidateNewStorage)
}

func (s *Server) checkS3Config(ctx context.Context, in *s3Input, prefix string, validate func(storage.S3Config) map[string]string) (storage.S3Config, map[string]string) {
	if in == nil {
		in = &s3Input{}
	}
	cfg := in.config()
	fields := map[string]string{}
	for k, v := range validate(cfg) {
		fields[prefix+k] = v
	}
	if _, bad := fields[prefix+"endpoint"]; !bad && !s.endpointAllowed(ctx, cfg.Endpoint) {
		fields[prefix+"endpoint"] = auth.FieldInvalid
	}
	return cfg, fields
}

// testS3 runs the S3 test and returns its findings.
func (s *Server) testS3(ctx context.Context, cfg storage.S3Config) []checkup.Finding {
	return checkup.S3Findings(s.runS3Test(ctx, cfg))
}

// testOffsiteS3 is testS3 for the off-site copy, which needs the listing.
func (s *Server) testOffsiteS3(ctx context.Context, cfg storage.S3Config) []checkup.Finding {
	return checkup.OffsiteS3Findings(s.runS3Test(ctx, cfg))
}

func (s *Server) runS3Test(ctx context.Context, cfg storage.S3Config) storage.S3TestReport {
	ctx, cancel := context.WithTimeout(ctx, storageTestTimeout)
	defer cancel()
	test := s.checker.TestS3
	if test == nil {
		test = storage.TestS3
	}
	rep := test(ctx, cfg)
	if rep.TestObjectKept {
		s.logger.WarnContext(ctx, "storage test: the bucket keeps versions and these keys may not delete one, "+
			"so the 64 KiB test object stays under .orrby-test/ as an old version with a delete marker; it can be deleted by hand",
			"bucket", cfg.Bucket)
	}
	return rep
}

// setupTestStorage tests S3 settings that are not saved yet.
func (s *Server) setupTestStorage(w http.ResponseWriter, r *http.Request) {
	if s.refuseSetup(w, r) {
		return
	}
	release, ok := s.beginStorageTest(w, r)
	if !ok {
		return
	}
	defer release()
	var req testStorageRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	cfg, fields := s.newStorageS3Config(r.Context(), &req.S3, "s3.")
	if len(fields) > 0 {
		writeValidation(w, "Some S3 settings are invalid.", fields)
		return
	}
	findings := s.testS3(r.Context(), cfg)
	writeJSON(w, http.StatusOK, testStorageResponse{OK: noProblem(findings), Findings: findings})
}

// vaultState reads the secrets store's state; with no store (tests), it is
// unlocked and empty.
func (s *Server) vaultState(ctx context.Context) (vaultJSON, error) {
	v := vaultJSON{KeyPath: s.secretKeyPath, Secrets: []vaultEntryJSON{}, Fingerprint: vaultFingerprint(nil, nil)}
	if s.secrets == nil {
		return v, nil
	}
	v.Locked, v.Reason = s.secrets.Locked(), string(s.secrets.LockReason())
	entries, err := s.secrets.List(ctx, "")
	if err != nil {
		return vaultJSON{}, err
	}
	for _, e := range entries {
		v.Secrets = append(v.Secrets, vaultEntryJSON{Name: e.Name, UpdatedAt: e.UpdatedAt})
	}
	versions, err := s.secretVersions(ctx)
	if err != nil {
		return vaultJSON{}, err
	}
	v.Fingerprint = vaultFingerprint(v.Secrets, versions)
	return v, nil
}

// secretVersions digests each stored secret's encrypted value: a new value,
// even the same second, gets a new random nonce, so a new digest. Only the
// digest leaves this function, never the value.
func (s *Server) secretVersions(ctx context.Context) (map[string][32]byte, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT name, value FROM secrets")
	if err != nil {
		return nil, fmt.Errorf("read the secrets' versions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][32]byte{}
	for rows.Next() {
		var name string
		var value []byte
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		out[name] = sha256.Sum256(value)
	}
	return out, rows.Err()
}

// checkupInput is what the checkup looks at, for st and cfg (nil unless S3
// is ready).
func (s *Server) checkupInput(ctx context.Context, st storage.Status, cfg *storage.S3Config) (checkup.Input, error) {
	v, err := s.vaultState(ctx)
	if err != nil {
		return checkup.Input{}, err
	}
	mounts, err := s.mountInputs(ctx)
	if err != nil {
		return checkup.Input{}, err
	}
	fc, guards, err := s.checkupFilesCrypt(ctx, st, cfg)
	if err != nil {
		return checkup.Input{}, err
	}
	return checkup.Input{
		Mounts:  mounts,
		DataDir: s.dataDir, SecretKeyPath: s.secretKeyPath, BaseURL: s.baseURL(),
		TrustedProxies: s.trusted, UntrustedProxy: s.proxyPeers.top(),
		Storage: st, S3: cfg,
		VaultLocked: v.Locked, VaultReason: v.Reason, SecretCount: len(v.Secrets),
		FilesCrypt: fc, Guards: guards,
	}, nil
}

// checkupFilesCrypt is the encryption of the files for the checkup: only
// when S3 is both the storage judged and the storage in effect (the wizard
// judges an unsaved choice, before any file is written). The bucket's
// guards go out on the network (and probe a version delete when the bucket
// is versioned): they are read only once the files are not off, and only
// with the saved S3 config (the overview passes an empty one and stays off
// the network).
func (s *Server) checkupFilesCrypt(ctx context.Context, st storage.Status, cfg *storage.S3Config) (*checkup.FilesCrypt, *storage.BucketGuards, error) {
	if _, cur := s.blobs.Current(); st.Kind != storage.KindS3 || cur.Kind != storage.KindS3 {
		return nil, nil, nil
	}
	row, err := s.q.GetFilesCrypt(ctx)
	if err != nil {
		return nil, nil, err
	}
	fc := &checkup.FilesCrypt{State: filecrypt.State(row.State), KeyPrepared: row.KeyID != "",
		Paused: row.Paused != 0, PauseReason: filecrypt.PauseReason(row.PauseReason),
		Problems: row.ProblemsCount, RecoveryShown: row.RecoveryShownAt.Valid}
	if fc.State == filecrypt.StateOff || cfg == nil || cfg.Bucket == "" {
		return fc, nil, nil
	}
	g, ok := s.bucketGuards(ctx)
	if !ok {
		return fc, nil, nil
	}
	return fc, &g, nil
}

func (s *Server) runCheckup(w http.ResponseWriter, r *http.Request, st storage.Status, cfg *storage.S3Config, planned ...setupCheckupMount) {
	in, err := s.checkupInput(r.Context(), st, cfg)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), storageTestTimeout)
	defer cancel()
	if len(planned) > 0 {
		in.Mounts = s.plannedMounts(ctx, planned)
	}
	c := s.checker
	if c.TestS3 == nil {
		c.TestS3 = storage.TestS3
	}
	writeJSON(w, http.StatusOK, c.Run(ctx, in))
}

// setupCheckup runs the checkup on the wizard's unsaved storage choice.
func (s *Server) setupCheckup(w http.ResponseWriter, r *http.Request) {
	if s.refuseSetup(w, r) {
		return
	}
	release, ok := s.beginStorageTest(w, r)
	if !ok {
		return
	}
	defer release()
	var req setupCheckupRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Mounts) > maxCheckedMounts {
		writeValidation(w, "Too many folders.", map[string]string{"mounts": auth.FieldInvalid})
		return
	}
	st := storage.Status{Kind: req.Backend, State: storage.StateReady}
	switch req.Backend {
	case storage.KindLocal:
		s.runCheckup(w, r, st, nil, req.Mounts...)
	case storage.KindS3:
		cfg, fields := s.newStorageS3Config(r.Context(), req.S3, "s3.")
		if len(fields) > 0 {
			writeValidation(w, "Some S3 settings are invalid.", fields)
			return
		}
		s.runCheckup(w, r, st, &cfg, req.Mounts...)
	case "":
		writeValidation(w, "Choose a storage.", map[string]string{"backend": auth.FieldRequired})
	default:
		writeValidation(w, "Choose a storage.", map[string]string{"backend": auth.FieldInvalid})
	}
}

// savedS3 reads the saved S3 config with its keys, and the state that
// follows from reading it.
func (s *Server) savedS3(ctx context.Context) (*storage.S3Config, storage.State, error) {
	var vault storage.SecretsReader = noSecrets{}
	if s.secrets != nil {
		vault = s.secrets
	}
	cfg, err := storage.LoadS3Config(ctx, s.q, vault)
	state, err := storage.StateFor(err)
	if err != nil || state != storage.StateReady {
		return nil, state, err
	}
	return &cfg, state, nil
}

// noSecrets is the secrets store of a server built without one.
type noSecrets struct{}

func (noSecrets) Get(context.Context, string) (secrets.Value, error) {
	return secrets.Value{}, secrets.ErrNotFound
}

// adminCheckup runs the checkup on the saved config.
func (s *Server) adminCheckup(w http.ResponseWriter, r *http.Request) {
	release, ok := s.beginStorageTest(w, r)
	if !ok {
		return
	}
	defer release()
	_, st := s.blobs.Current()
	var cfg *storage.S3Config
	if st.Kind == storage.KindS3 && st.State == storage.StateReady {
		c, state, err := s.savedS3(r.Context())
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		cfg, st.State = c, state
	}
	s.runCheckup(w, r, st, cfg)
}

// setting reads a setting, def when it is missing.
func (s *Server) setting(ctx context.Context, key, def string) (string, error) {
	v, err := s.q.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	return v, err
}

// storageState is GET /admin/storage's answer.
func (s *Server) storageState(ctx context.Context) (adminStorageResponse, error) {
	_, st := s.blobs.Current()
	v, err := s.vaultState(ctx)
	if err != nil {
		return adminStorageResponse{}, err
	}
	resp := adminStorageResponse{Backend: st.Kind, State: st.State, DataDir: s.dataDir, Vault: v,
		Mounts: []adminMountJSON{}, AvailableMounts: []availableMountJSON{}, OrphanSweep: s.lastSweepJSON()}
	if resp.Backend == "" {
		resp.Backend = storage.KindLocal
	}
	if resp.Mode, err = s.setting(ctx, settingStorageMode, "managed"); err != nil {
		return adminStorageResponse{}, err
	}
	if resp.Mounts, resp.AvailableMounts, err = s.mountsState(ctx); err != nil {
		return adminStorageResponse{}, err
	}
	mv, err := s.moveState(ctx)
	if err != nil {
		return adminStorageResponse{}, err
	}
	resp.Move, resp.Old = mv.Move, mv.Old
	if resp.Backend != storage.KindS3 {
		return resp, nil
	}
	row, err := s.filesCryptRow(ctx)
	if err != nil {
		return adminStorageResponse{}, err
	}
	if resp.Encryption, err = s.filesEncryptionOf(ctx, row); err != nil {
		return adminStorageResponse{}, err
	}
	s3 := &adminS3JSON{}
	for key, dst := range map[string]*string{
		storage.SettingS3Endpoint: &s3.Endpoint, storage.SettingS3Region: &s3.Region,
		storage.SettingS3Bucket: &s3.Bucket, storage.SettingS3Prefix: &s3.Prefix,
	} {
		if *dst, err = s.setting(ctx, key, ""); err != nil {
			return adminStorageResponse{}, err
		}
	}
	ps, err := s.setting(ctx, storage.SettingS3PathStyle, "false")
	if err != nil {
		return adminStorageResponse{}, err
	}
	s3.PathStyle = ps == "true"
	if !v.Locked {
		for _, e := range v.Secrets {
			s3.AccessKeySet = s3.AccessKeySet || e.Name == storage.SecretS3AccessKey
			s3.SecretKeySet = s3.SecretKeySet || e.Name == storage.SecretS3SecretKey
		}
	}
	resp.S3 = s3
	return resp, nil
}

// adminStorage describes the storage. The keys are never sent.
func (s *Server) adminStorage(w http.ResponseWriter, r *http.Request) {
	resp, err := s.storageState(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// reloadS3 rebuilds the S3 storage from what is saved and puts it in place
// (or Unavailable with the state that keeps it from being built), without a
// restart. Callers hold storageMu, or run setup.
func (s *Server) reloadS3(ctx context.Context) error {
	cfg, state, err := s.savedS3(ctx)
	if err != nil {
		return err
	}
	if state == storage.StateReady {
		b, err := s.newS3(*cfg)
		if err == nil {
			s.blobs.Set(b, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
			return nil
		}
		s.logger.Error("build the S3 storage", "error", err.Error())
		state = storage.StateMisconfigured
	}
	s.blobs.Set(storage.Unavailable{State: state}, storage.Status{Kind: storage.KindS3, State: state})
	return nil
}

// fixedKeys hands LoadS3Config the keys of a request instead of the stored
// ones, to test them before they are saved.
type fixedKeys struct{ access, secret secrets.Value }

func (k fixedKeys) Get(_ context.Context, name string) (secrets.Value, error) {
	switch name {
	case storage.SecretS3AccessKey:
		return k.access, nil
	case storage.SecretS3SecretKey:
		return k.secret, nil
	}
	return secrets.Value{}, secrets.ErrNotFound
}

// adminS3Keys tests new S3 keys with the saved settings, and saves them and
// rebuilds the storage only when no finding is a problem. The test runs
// without storageMu (it may take storageTestTimeout); saveS3Keys takes it
// and checks again that nothing changed meanwhile.
func (s *Server) adminS3Keys(w http.ResponseWriter, r *http.Request) {
	var req s3KeysRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	release, ok := s.beginStorageTest(w, r)
	if !ok {
		return
	}
	released := false
	defer func() {
		if !released {
			release()
		}
	}()
	ctx := r.Context()
	if ae, err := s.keysRefusalNow(ctx); err != nil || ae != nil {
		s.writeTxError(w, r, errors.Join(err, errorOrNil(ae)))
		return
	}
	keys := fixedKeys{secrets.NewValue(req.AccessKey), secrets.NewValue(req.SecretKey)}
	fields := map[string]string{}
	if keys.access.IsZero() {
		fields["accessKey"] = auth.FieldRequired
	}
	if keys.secret.IsZero() {
		fields["secretKey"] = auth.FieldRequired
	}
	if len(fields) > 0 {
		writeValidation(w, "Enter both keys.", fields)
		return
	}
	cfg, err := storage.LoadS3Config(ctx, s.q, keys)
	if err != nil {
		s.internalError(w, r, fmt.Errorf("read the S3 settings: %w", err))
		return
	}
	findings := s.testS3(ctx, cfg)
	release()
	released = true
	saved := noProblem(findings)
	if saved {
		if err := s.saveS3Keys(ctx, cfg, keys); err != nil {
			s.writeTxError(w, r, err)
			return
		}
		s.logger.InfoContext(ctx, "admin: S3 keys replaced", "admin", currentSession(r).user.Username)
	}
	resp, err := s.storageState(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s3KeysResponse{Saved: saved, Findings: findings, Storage: resp})
}

// vaultResetCopy names the database copies taken before a vault reset
// (orrby-before-vault-reset-<stamp>.db).
const vaultResetCopy = "vault-reset"

// keysRefusalNow is keysRefusal for the instance as it is now.
func (s *Server) keysRefusalNow(ctx context.Context) (*apiError, error) {
	backend, err := s.setting(ctx, storage.SettingKind, storage.KindLocal)
	if err != nil {
		return nil, err
	}
	if ae := keysRefusal(backend, s.secrets == nil || s.secrets.Locked()); ae != nil {
		return ae, nil
	}
	// 1.10.0: not during a storage move before its switch (R7).
	var ae *apiError
	if err := s.storageChangeRefusal(ctx, false); errors.As(err, &ae) {
		return ae, nil
	} else if err != nil {
		return nil, err
	}
	return nil, nil
}

// errorOrNil keeps a nil *apiError from becoming a non-nil error.
func errorOrNil(ae *apiError) error {
	if ae == nil {
		return nil
	}
	return ae
}

// saveS3Keys stores keys tested with cfg and rebuilds the storage, under
// storageMu: it checks again, under the lock, that keys may still be saved
// (the vault may have been reset meanwhile) and that the settings are still
// those of cfg.
func (s *Server) saveS3Keys(ctx context.Context, cfg storage.S3Config, keys fixedKeys) error {
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	if ae, err := s.keysRefusalNow(ctx); err != nil || ae != nil {
		return errors.Join(err, errorOrNil(ae))
	}
	now, err := storage.LoadS3Config(ctx, s.q, keys)
	if err != nil {
		return fmt.Errorf("read the S3 settings: %w", err)
	}
	if !sameS3Settings(now, cfg) {
		return errStorageChanged
	}
	err = s.withSQLTx(ctx, func(tx *sql.Tx, q *store.Queries) error {
		if err := s.audit(ctx, q, nil, storageEvent("s3_keys")); err != nil { // #277
			return err
		}
		if err := s.putSecretTx(ctx, tx, storage.SecretS3AccessKey, keys.access); err != nil {
			return err
		}
		return s.putSecretTx(ctx, tx, storage.SecretS3SecretKey, keys.secret)
	})
	if errors.Is(err, secrets.ErrLocked) {
		return errVaultLocked
	}
	if err != nil {
		return err
	}
	return s.reloadS3(ctx)
}

// adminVaultReset erases every secret to leave a locked store, after a copy
// of the database in <data dir>/backups (as before a migration): with
// secret.key found later, the copy gives the secrets back.
func (s *Server) adminVaultReset(w http.ResponseWriter, r *http.Request) {
	var req vaultResetRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	if s.secrets == nil || s.dataDir == "" {
		s.internalError(w, r, errors.New("vault reset: no secrets store or data directory"))
		return
	}
	s.storageMu.Lock()
	defer s.storageMu.Unlock()

	v, err := s.vaultState(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if ae := resetRefusal(req, v); ae != nil {
		s.writeTxError(w, r, ae)
		return
	}
	// 1.10.0: not during a storage move before its switch, nor while an
	// old S3 storage is kept (R7).
	if err := s.storageChangeRefusal(ctx, true); err != nil {
		s.writeTxError(w, r, err)
		return
	}
	// R8: the files key is judged before anything, the copy included.
	keyReset, reason, err := s.judgeFilesKeyReset(ctx, req.RecoveryKey)
	if ae := filesKeyResetRefusal(err); ae != nil {
		s.auditAloneAll(r, []audit.Event{filesKeyRefusedEvent(s.now(), reason, "admin")})
		s.writeTxError(w, r, ae)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	entries := v.Secrets
	admin := currentSession(r).user.Username
	if s.testHookVaultResetJudged != nil {
		s.testHookVaultResetJudged()
	}
	// Whether to begin is the request's to say (#329): an administrator
	// demoted or disabled while the request ran resets nothing, and no copy
	// is taken. Once begun, the reset runs to its end on a context detached
	// from the client (a reset cut after the erase would leave the storage
	// built on the erased keys); secrets.Reset asks again under the write
	// lock, which the detached context still answers (inflight.Cause).
	if cause := inflight.Cause(ctx); cause != nil {
		s.internalError(w, r, cause)
		return
	}
	ctx = context.WithoutCancel(ctx)
	backups := filepath.Join(s.dataDir, "backups")
	backup, err := db.BackupBefore(ctx, s.db, backups, vaultResetCopy, s.now(), s.logger)
	if err != nil {
		s.internalError(w, r, fmt.Errorf("vault reset: copy the database first: %w; nothing was erased", err))
		return
	}
	resetErr := s.resetVaultKeeping(ctx, keyReset)
	// Rebuild the storage whatever happened: a reset can erase the secrets
	// and still fail to put the new key in place.
	if backend, err := s.setting(ctx, storage.SettingKind, storage.KindLocal); err == nil && backend == storage.KindS3 {
		if err := s.reloadS3(ctx); err != nil {
			resetErr = errors.Join(resetErr, err)
		}
	}
	s.addonsAfterVaultReset(ctx)
	if resetErr != nil {
		// The secrets may be gone all the same: the attempt is logged (#277).
		failed := storageEvent("vault_reset")
		failed.Details["reason"] = "failed"
		s.auditAloneAll(r, []audit.Event{failed})
		s.logger.ErrorContext(ctx, "admin: vault reset failed", "admin", admin, "backup", backup, "error", resetErr.Error())
		s.internalError(w, r, resetErr)
		return
	}
	// Older copies go once the reset succeeded, never for a reset refused
	// (secrets.Reset asks the request again) or failed: the one just taken
	// is kept whatever happens. A failure to prune only fills the disk a
	// little (#329).
	if err := db.PruneBefore(backups, vaultResetCopy, keepVaultResetCopies, backup); err != nil {
		s.logger.WarnContext(ctx, "vault reset: remove old database copies", "dir", backups, "error", err.Error())
	}
	s.auditAloneAll(r, []audit.Event{storageEvent("vault_reset")}) // #277
	s.logger.WarnContext(ctx, "admin: secrets store reset, every secret erased",
		"admin", admin, "count", len(entries), "backup", backup)
	resp, err := s.storageState(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// mountsState lists the mounted spaces and the folders that could become
// one, for GET /admin/storage.
func (s *Server) mountsState(ctx context.Context) ([]adminMountJSON, []availableMountJSON, error) {
	rows, err := s.q.ListMounts(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list the mounted spaces: %w", err)
	}
	mounts := make([]adminMountJSON, 0, len(rows))
	byPath := map[string]int64{}
	for _, row := range rows {
		m, err := s.adminMount(ctx, s.q, row.Space)
		if err != nil {
			return nil, nil, err
		}
		mounts = append(mounts, m)
		byPath[row.Space.RootPath.String] = row.Space.ID
	}
	offered, err := setup.Offer(s.mountsDir, s.dataDir)
	if err != nil {
		return nil, nil, fmt.Errorf("list the folders to mount: %w", err)
	}
	available := make([]availableMountJSON, 0, len(offered))
	for _, o := range offered {
		available = append(available, availableMountJSON{Path: o.Path, Name: o.Name, Problem: o.Problem,
			ReadOnlyFS: o.ReadOnlyFS, Mounted: byPath[o.Path]})
	}
	return mounts, available, nil
}

// inotifyLimitPath holds the inotify watch limit the checkup shows.
const inotifyLimitPath = "/proc/sys/fs/inotify/max_user_watches"

// mountInputs is what the checkup looks at for each mounted space.
func (s *Server) mountInputs(ctx context.Context) ([]checkup.MountInput, error) {
	rows, err := s.q.ListMounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the mounted spaces: %w", err)
	}
	limit := 0
	if b, err := os.ReadFile(inotifyLimitPath); err == nil {
		limit, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	out := make([]checkup.MountInput, 0, len(rows))
	for _, row := range rows {
		sp := row.Space
		st, err := s.mounts.Status(sp.ID)
		if err != nil {
			st = space.Status{SpaceID: sp.ID, Progress: space.Progress{State: space.State(row.Mount.State)}}
			if errors.Is(err, space.ErrOffline) {
				st.Progress.State = space.StateOffline
			}
		}
		probe := space.ProbeMount(ctx, space.MountConfig{SpaceID: sp.ID, Root: sp.RootPath.String,
			MountsDir: s.mountsDir, DataDir: s.dataDir, ReadOnly: sp.ReadOnly, ShowHidden: row.Mount.ShowHidden,
			TrashMark: row.Mount.TrashMark.String})
		out = append(out, checkup.MountInput{SpaceID: sp.ID, Name: sp.Name, ReadOnly: sp.ReadOnly,
			Probe: probe, Status: st, WatchLimit: limit})
	}
	return out, nil
}
