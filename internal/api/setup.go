package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/quelquun667/orrby/internal/accounts"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverzone"
	"github.com/quelquun667/orrby/internal/setup"
	"github.com/quelquun667/orrby/internal/storage"
)

const (
	// setupCodeHeader carries the setup code on every setup route but
	// GET /setup/status.
	setupCodeHeader    = "X-Setup-Code"
	settingSetupDone   = "setup_done"
	settingStorageMode = "storage_mode"
	// storageMounted is the "existing folders" storage mode: mounted spaces
	// only, no personal managed space (PLAN §3.2).
	storageMounted = "mounted"
)

type setupRequest struct {
	Admin struct {
		Username string `json:"username"`
		Password string `json:"password"`
	} `json:"admin"`
	Audience string `json:"audience"`
	Storage  struct {
		Mode    string   `json:"mode"`
		Backend string   `json:"backend"`
		S3      *s3Input `json:"s3"`
		// Encrypt (1.12.0, S3 only): make the files key now; nothing is
		// encrypted before the recovery key is downloaded (R7, A-M3).
		Encrypt bool `json:"encrypt,omitempty"`
		Mounts  []struct {
			Path     string `json:"path"`
			ReadOnly bool   `json:"readOnly"`
		} `json:"mounts"`
	} `json:"storage"`
}

// setupMount is a validated mount from a setup request.
type setupMount struct {
	path, name string
	readOnly   bool
}

// validateSetup checks a setup request. It returns the field errors (dotted
// paths from the body root) and the mounts to create.
func validateSetup(req setupRequest, mountsDir, dataDir string) (map[string]string, []setupMount) {
	fields := map[string]string{}
	if code := auth.ValidateUsername(req.Admin.Username); code != "" {
		fields["admin.username"] = code
	}
	if code := auth.CheckAccountPassword(auth.DefaultAccountRule, req.Admin.Password, req.Admin.Username); code != "" {
		fields["admin.password"] = code
	}
	switch req.Audience {
	case "personal", "team":
	case "":
		fields["audience"] = auth.FieldRequired
	default:
		fields["audience"] = auth.FieldInvalid
	}
	switch req.Storage.Backend {
	case storage.KindLocal:
		if req.Storage.Encrypt {
			fields["storage.encrypt"] = auth.FieldInvalid
		}
	case storage.KindS3:
		// The endpoint's addresses are checked by the handler (s3Config),
		// which can resolve it.
		in := req.Storage.S3
		if in == nil {
			in = &s3Input{}
		}
		for k, v := range in.config().ValidateNewStorage() {
			fields["storage.s3."+k] = v
		}
	case "":
		fields["storage.backend"] = auth.FieldRequired
	default:
		fields["storage.backend"] = auth.FieldInvalid
	}

	var mounts []setupMount
	switch req.Storage.Mode {
	case "managed":
		// Mounts only apply to the "mounted" and "both" modes.
	case "mounted", "both":
		if len(req.Storage.Mounts) == 0 {
			fields["storage.mounts"] = auth.FieldRequired
			break
		}
		seen := map[string]bool{}
		for _, m := range req.Storage.Mounts {
			// The wizard offers the folders directly under the mounts
			// folder (CheckMount); the path rules then refuse the data
			// folder, by path and by file identity (#33).
			name, err := setup.CheckMount(mountsDir, m.Path)
			resolved, reason := setup.ResolveMount(m.Path, mountsDir, dataDir)
			// One folder once, also under two names (a bind mount).
			key := resolved
			if id, ok := rootIdentity(resolved); ok {
				key = fmt.Sprintf("%d:%d", id.Dev, id.Ino)
			}
			if err != nil || reason != "" || seen[key] {
				fields["storage.mounts"] = auth.FieldInvalid
				mounts = nil
				break
			}
			seen[key] = true
			mounts = append(mounts, setupMount{path: resolved, name: name, readOnly: m.ReadOnly})
		}
	case "":
		fields["storage.mode"] = auth.FieldRequired
	default:
		fields["storage.mode"] = auth.FieldInvalid
	}
	return fields, mounts
}

func isSetupDone(ctx context.Context, q *store.Queries) (bool, error) {
	_, err := q.GetSetting(ctx, settingSetupDone)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// refuseIfSetupDone answers 409 setup_done (and returns true) once setup ran.
func (s *Server) refuseIfSetupDone(w http.ResponseWriter, r *http.Request) bool {
	done, err := isSetupDone(r.Context(), s.q)
	if err != nil {
		s.internalError(w, r, err)
		return true
	}
	if done {
		writeError(w, http.StatusConflict, "setup_done", "Setup has already been done.")
		return true
	}
	return false
}

// SetupCode is the code the setup routes require, "" once setup is done.
// Orrby prints it in its logs at startup.
func (s *Server) SetupCode() string {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	return s.setupCode
}

func (s *Server) clearSetupCode() {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	s.setupCode = ""
	s.expiredSetupCode = ""
}

// PrintSetupCode prints the setup code in the log (Options.PrintSetupCode)
// while setup is not done, and starts its hour (auth.SetupCodeLifetime).
// Orrby calls it once, at startup.
func (s *Server) PrintSetupCode() {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if s.setupCode == "" {
		return
	}
	s.setupCodeAt = s.now()
	if s.printSetupCode != nil {
		s.printSetupCode(s.setupCode)
	}
}

// touchSetupCode starts the code's hour again, when code is the code in force
// (code "": whatever it is, if setup is not done).
func (s *Server) touchSetupCode(code string) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if s.setupCode != "" && (code == "" || s.setupCode == code) {
		s.setupCodeAt = s.now()
	}
}

// renewSetupCode returns the setup code, "" once setup is done. A code that
// nobody has used for auth.SetupCodeLifetime or more (setupCodeAt: when it
// was printed, then when a request last sent it) is replaced first: a new
// one is drawn and printed like the first, and expired is true. It does not
// expire while a restore download from a bucket runs: the wizard may wait
// for it for hours. Then the code is returned as it is, and setupCodeAt is
// not touched, whatever the request sent: the hour starts again when the
// download ends (runDownload), and with each right code (requireSetupCode),
// never with a wrong one or with none. Nothing is drawn
// while nobody asks, so an idle instance does not fill its log; under
// setupMu, requests that come together after the hour draw one code only.
// The limiter on wrong codes is left as it is.
func (s *Server) renewSetupCode() (code string, expired bool, err error) {
	// Read before setupMu, which is never held while restore.mu is taken.
	downloading := s.downloading() != ""
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if s.setupCode == "" {
		return "", false, nil
	}
	if downloading {
		return s.setupCode, false, nil
	}
	if !auth.SetupCodeExpired(s.setupCodeAt, s.now()) {
		return s.setupCode, false, nil
	}
	fresh, err := auth.NewSetupCode()
	if err != nil {
		return "", false, err
	}
	s.expiredSetupCode = s.setupCode
	s.setupCode = fresh
	s.setupCodeAt = s.now()
	if s.printSetupCode != nil {
		s.printSetupCode(fresh)
	}
	return fresh, true, nil
}

// typedExpiredSetupCode reports whether typed is the code that the last
// renewal replaced.
func (s *Server) typedExpiredSetupCode(typed string) bool {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	return auth.SetupCodeMatches(s.expiredSetupCode, typed)
}

// requireSetupCode lets a request through only when its X-Setup-Code header
// is the setup code; otherwise it answers 403 setup_code_invalid, or 429 after
// setupCodeMaxPerIP wrong codes from one client, and returns false. A right
// code gives its count back, and the client stays in the limiter's table, so
// a flood of wrong codes from elsewhere cannot push it out.
//
// A code that nobody has used for an hour or more (a right code sent starts
// the hour again) is replaced by the first request that passes the limiter,
// right code or not, never while a restore download runs (renewSetupCode), and
// that request, like any later one with the replaced code, gets 403
// setup_code_expired.
// The replaced code gives its count back like a right one; any other code
// stays counted as wrong.
//
// No code means setup is done: one that finished after this request passed
// refuseIfSetupDone clears it (clearSetupCode). The answer is then 409
// setup_done, as if the request had come a moment later, not 403: the caller
// sent the right code, and it is not counted as a wrong one.
func (s *Server) requireSetupCode(w http.ResponseWriter, r *http.Request) bool {
	if s.SetupCode() == "" {
		writeError(w, http.StatusConflict, "setup_done", "Setup has already been done.")
		return false
	}
	key := limitIP(s.clientIP(r))
	attempt, ok, wait := s.setupCodeByIP.Take(key)
	if !ok {
		writeRateLimited(w, wait)
		return false
	}
	typed := r.Header.Get(setupCodeHeader)
	code, renewed, err := s.renewSetupCode()
	if err != nil {
		attempt.Undo()
		s.internalError(w, r, err)
		return false
	}
	if code == "" {
		attempt.Undo()
		writeError(w, http.StatusConflict, "setup_done", "Setup has already been done.")
		return false
	}
	if stale := s.typedExpiredSetupCode(typed); renewed || stale {
		if stale {
			attempt.UndoKeep()
		}
		writeError(w, http.StatusForbidden, "setup_code_expired",
			"The setup code has expired. Orrby printed a new one in its logs.")
		return false
	}
	if !auth.SetupCodeMatches(code, typed) {
		writeError(w, http.StatusForbidden, "setup_code_invalid",
			"The setup code is missing or wrong. Orrby prints it in its logs at startup.")
		return false
	}
	attempt.UndoKeep() // the client keeps its place in the table, see auth.Attempt.UndoKeep
	s.touchSetupCode(code)
	return true
}

// refuseSetup answers and returns true when a setup route must not run: setup
// is done (409), or the setup code is missing or wrong (403, 429).
func (s *Server) refuseSetup(w http.ResponseWriter, r *http.Request) bool {
	return s.refuseIfSetupDone(w, r) || !s.requireSetupCode(w, r)
}

func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) {
	done, err := isSetupDone(r.Context(), s.q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"done": done})
}

// setupVerifyCode lets the wizard check the code on its first screen.
func (s *Server) setupVerifyCode(w http.ResponseWriter, r *http.Request) {
	if s.refuseSetup(w, r) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) setupMounts(w http.ResponseWriter, r *http.Request) {
	if s.refuseSetup(w, r) {
		return
	}
	mounts, err := setup.Offer(s.mountsDir, s.dataDir)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]setup.Mount{"mounts": mounts})
}

var errSetupDone = &apiError{status: http.StatusConflict, code: "setup_done", message: "Setup has already been done."}

// setup creates the first admin, their personal space (not in the "mounted"
// mode), the mounted spaces and the instance settings in one transaction,
// then logs the admin in. It needs the setup code, which it then forgets. The
// transaction takes the write lock before checking setup_done, so concurrent
// setups make exactly one admin.
func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.setupByIP.Hit(limitIP(s.clientIP(r))); !ok {
		writeRateLimited(w, wait)
		return
	}
	if s.refuseSetup(w, r) {
		return
	}
	// Not while a backup is restored (setup_restore.go): 409 restore_running.
	release, ok := s.beginSetup(w)
	if !ok {
		return
	}
	defer release()
	var req setupRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	fields, mounts := validateSetup(req, s.mountsDir, s.dataDir)
	var s3cfg storage.S3Config
	if req.Storage.Backend == storage.KindS3 && len(fields) == 0 {
		var s3fields map[string]string
		s3cfg, s3fields = s.newStorageS3Config(r.Context(), req.Storage.S3, "storage.s3.")
		maps.Copy(fields, s3fields)
	}
	if len(fields) > 0 {
		writeValidation(w, "Some fields are invalid.", fields)
		return
	}
	if req.Storage.Backend == storage.KindS3 {
		if s.putSecretTx == nil {
			s.internalError(w, r, errors.New("setup: S3 chosen without a secrets store"))
			return
		}
		// S3 cannot be changed after setup (v0.1): setup refuses to start
		// on one that does not work, and creates nothing.
		release, ok := s.beginStorageTest(w, r)
		if !ok {
			return
		}
		findings := s.testS3(r.Context(), s3cfg)
		release()
		if setupStorageTestFailed(findings) {
			writeErrorBody(w, http.StatusUnprocessableEntity, errorDetail{Code: "storage_test_failed",
				Message: "The S3 storage does not work: nothing was created.", Findings: findings})
			return
		}
	}

	hash, err := auth.HashPassword(r.Context(), req.Admin.Password, s.params)
	if err != nil {
		s.hashFailed(w, r, err)
		return
	}
	var admin store.User
	var device deviceToken
	var mounted []int64
	var filesKey *filecrypt.Keyring
	err = s.withSQLTx(r.Context(), func(tx *sql.Tx, q *store.Queries) error {
		done, err := isSetupDone(r.Context(), q)
		if err != nil {
			return err
		}
		if done {
			return errSetupDone
		}
		admin, err = createLocalUser(r.Context(), q, req.Admin.Username, hash, true,
			req.Storage.Mode != storageMounted)
		if err != nil {
			return err
		}
		// Setup logs the admin in, so it counts as their first login.
		admin.LastLoginAt = sql.NullInt64{Int64: s.now().Unix(), Valid: true}
		if err := q.SetUserLastLogin(r.Context(), store.SetUserLastLoginParams{
			LastLoginAt: admin.LastLoginAt, ID: admin.ID,
		}); err != nil {
			return err
		}
		// The admin proved who they are: their network and this browser
		// become known places (issue #86), so failures from elsewhere cannot
		// lock them out before their first login.
		if device, _, err = s.recordPlace(r.Context(), q, admin.ID, nil, limitIP(s.clientIP(r)), deviceToken{}, 0); err != nil {
			return err
		}
		// The admin role already gives full control of every space
		// (internal/access), so the admin gets no access entry: a leftover one
		// would outlive a later demotion. A mounted space is the admins'
		// alone until they give others access (#34).
		mounted = mounted[:0]
		for _, m := range mounts {
			sp, err := q.CreateSpace(r.Context(), store.CreateSpaceParams{
				Name: m.name, Type: "mounted",
				RootPath: sql.NullString{String: m.path, Valid: true}, ReadOnly: m.readOnly,
			})
			if err != nil {
				return err
			}
			if err := q.CreateMount(r.Context(), store.CreateMountParams{SpaceID: sp.ID}); err != nil {
				return err
			}
			mounted = append(mounted, sp.ID)
		}
		settings := map[string]string{
			settingSetupDone:    "true",
			"audience":          req.Audience,
			settingStorageMode:  req.Storage.Mode,
			storage.SettingKind: req.Storage.Backend,
			// A new installation follows the machine's zone (#168).
			serverzone.SettingKey: serverzone.FollowMachine,
		}
		if req.Storage.Backend == storage.KindS3 {
			maps.Copy(settings, s3Settings(s3cfg))
		}
		for key, value := range settings {
			if err := q.SetSetting(r.Context(), store.SetSettingParams{Key: key, Value: value}); err != nil {
				return err
			}
		}
		if err := s.audit(r.Context(), q, r, audit.Event{Action: audit.SettingSetup, Actor: actorOf(admin)}); err != nil { // #277
			return err
		}
		// The keys are written in the same transaction as the settings:
		// a setup cut in between leaves nothing, never S3 without keys.
		if req.Storage.Backend == storage.KindS3 {
			if err := s.putSecretTx(r.Context(), tx, storage.SecretS3AccessKey, s3cfg.AccessKey); err != nil {
				return setupSecretError(err)
			}
			if err := s.putSecretTx(r.Context(), tx, storage.SecretS3SecretKey, s3cfg.SecretKey); err != nil {
				return setupSecretError(err)
			}
			// The files key, in the same transaction; the state stays off
			// until the summary's button starts the pass (A-M3).
			if req.Storage.Encrypt {
				if filesKey, err = s.makeSetupFilesKey(r.Context(), tx, q); err != nil {
					return setupSecretError(err)
				}
			}
		}
		return nil
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.clearSetupCode()
	if filesKey != nil {
		s.factory.Crypt().SetRing(filesKey)
	}
	// The objects a restore that failed or was left wrote to the local
	// storage are of no use to this new server (restore_ledger.go).
	s.settleRestoreLedger(r.Context(), nil)
	// An archive sent to restore is of no use once setup is done; the next
	// start would remove it too (initRestore). A PATCH still under way
	// writes at most the size its creation checked, to a removed file. A
	// download from a bucket is stopped first, and waited for; one being
	// set up sees the mark and does not start.
	s.markSetupDone()
	s.stopDownload("")
	if dir := s.restoreUploadDir(); dir != "" {
		if err := os.RemoveAll(dir); err != nil {
			s.logger.WarnContext(r.Context(), "setup: remove the archives sent to restore", "error", err.Error())
		}
	}
	// The first scans start once the spaces are committed.
	for _, id := range mounted {
		s.startMount(r.Context(), id)
	}
	if req.Storage.Backend == storage.KindS3 {
		s.storageMu.Lock()
		err := s.reloadS3(r.Context())
		s.storageMu.Unlock()
		if err != nil {
			// Saved: the admin repairs it in Administration > Storage.
			s.logger.ErrorContext(r.Context(), "setup: build the S3 storage", "error", err.Error())
		}
	}
	// What a restore to a bucket wrote (restore_ledger_s3.go): removed when
	// this server runs on that bucket (its new database names none of it),
	// otherwise left as a list. What cannot be removed now is tried again at
	// the next start.
	if cur, ok, err := s3IdentityOf(r.Context(), s.q); err != nil {
		s.logger.WarnContext(r.Context(), "setup: read the storage settings to settle the S3 ledger", "error", err.Error())
	} else {
		s.settleRestoreLedgerS3(r.Context(), s.currentStorage(), cur, ok, namedBy(s.q))
	}

	if err := s.startSession(w, r, admin, false, device.key); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.setDeviceCookie(w, r, admin.ID, device.token)
	resp, err := s.userResponse(r.Context(), admin)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

// s3Settings are the settings rows of an S3 config (keys excluded).
func s3Settings(c storage.S3Config) map[string]string {
	return map[string]string{
		storage.SettingS3Endpoint:  c.Endpoint,
		storage.SettingS3Region:    c.Region,
		storage.SettingS3Bucket:    c.Bucket,
		storage.SettingS3Prefix:    c.Prefix,
		storage.SettingS3PathStyle: strconv.FormatBool(c.PathStyle),
	}
}

// setupSecretError maps a failure to store the S3 keys during setup.
func setupSecretError(err error) error {
	if errors.Is(err, secrets.ErrLocked) {
		return errVaultLocked
	}
	return err
}

// createLocalUser creates a local user, with their personal managed space
// when personalSpace is set.
func createLocalUser(ctx context.Context, q *store.Queries, username, hash string, isAdmin, personalSpace bool) (store.User, error) {
	user, err := q.CreateUser(ctx, store.CreateUserParams{
		Username:     username,
		PasswordHash: sql.NullString{String: hash, Valid: true},
		IsAdmin:      isAdmin,
		Source:       "local",
	})
	if err != nil {
		return store.User{}, err
	}
	if !personalSpace {
		return user, nil
	}
	if err := accounts.CreatePersonalSpace(ctx, q, user.ID, username, time.Now()); err != nil {
		return store.User{}, err
	}
	return user, nil
}

// hasPersonalSpaces reports whether users get a personal managed space: in
// every storage mode but "mounted".
func hasPersonalSpaces(ctx context.Context, q *store.Queries) (bool, error) {
	return accounts.HasPersonalSpaces(ctx, q)
}
