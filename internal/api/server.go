package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
	"github.com/quelquun667/orrby/internal/history"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/tasks"
	"github.com/quelquun667/orrby/internal/tools"
	"github.com/quelquun667/orrby/internal/update"
)

// Rate limits. Login attempts are counted per (client IP, username), per
// client IP and per username; a successful login clears the first and does
// not count in the others. A network or device the user logged in from in the
// last 60 days skips the per-username limit (see knownlogin.go); a device is
// then counted per (device, username) like an address. Successful logins are
// counted per client IP and per username, so that a right password cannot
// keep the password hash busy. Setup attempts and wrong setup codes are
// counted per client IP. An IPv6 client counts as its /64 (see limitIP). Each limiter
// tracks at most limiterMaxKeys keys and never forgets one whose window is
// running; past that, new keys are counted in a sketch (see auth.Limiter):
// each keeps a budget of its own, which a collision may make smaller (never
// larger), and its Retry-After can reach two windows.
const (
	loginMaxPerUser = 5
	loginMaxPerIP   = 50
	loginMaxPerName = 30
	// loginOKMax is the number of successful logins allowed per loginWindow,
	// per client IP and per username.
	loginOKMax    = 30
	loginWindow   = 15 * time.Minute
	setupMaxPerIP = 10
	setupWindow   = 15 * time.Minute
	// setupCodeMaxPerIP is the number of wrong setup codes allowed per
	// setupWindow; right codes do not count.
	setupCodeMaxPerIP = 10
	limiterMaxKeys    = 10_000
)

// Options configure the API server.
type Options struct {
	// BackupDir is the folder of the automatic server backups (issue #23);
	// "": <DataDir>/server-backups.
	BackupDir string
	Logger    *slog.Logger
	DB        *sql.DB // migrated database
	// BaseURL is ORRBY_BASE_URL, the instance's public URL ("" if unset): it
	// wins over the address saved in Administration > Security (#95,
	// base_url.go). The address in effect is the accepted Origin, and https
	// makes cookies Secure.
	BaseURL   string
	MountsDir string
	// Mounts runs the mounted spaces (nil: a stub manager that knows none).
	Mounts         space.Mounts
	TrustedProxies []netip.Prefix
	// PrintSetupCode writes a setup code in the log: the one drawn at startup
	// (Server.PrintSetupCode) and each one that replaces an expired code. Nil
	// prints nothing.
	PrintSetupCode func(code string)
	// PasswordParams are the argon2id costs for new hashes; zero means
	// auth.DefaultParams. Tests lower them.
	PasswordParams auth.Params
	// Storage keeps the blobs of managed spaces. A *storage.Holder (internal/app)
	// lets the server replace it without a restart (S3 keys entered again);
	// any other storage is wrapped in one, as ready.
	Storage storage.Storage
	// DataDir is ORRBY_DATA_DIR, which the checkup looks at ("" in tests) and
	// GET /admin/about reports.
	DataDir string
	// Version is the build's version (main.version), reported by
	// GET /admin/about; SchemaVersion is what db.Migrate returned.
	Version       string
	SchemaVersion int64
	// Updates is the check for a new version (internal/update; nil: none,
	// the switch is saved all the same). Install is update.InstallKind.
	Updates UpdateChecker
	Install string
	// SecretKeyPath is the secrets store's key file (config.SecretKeyPath).
	SecretKeyPath string
	// UploadDir holds unfinished uploads (absolute path, created if missing).
	UploadDir string
	// Secrets keeps encrypted credentials (S3 keys, add-on secrets). Nothing
	// uses it yet; it may be nil in tests.
	Secrets *secrets.Store
	// MemoryTotal is the memory of the machine or its container, in bytes
	// (internal/sysmem; 0: unknown), which sizes the previews.
	MemoryTotal int64
	// HeavySlots limits the heavy jobs running at once, shared with the
	// addons (internal/scheduler, ORRBY_HEAVY_JOBS). nil: no limit (tests).
	HeavySlots HeavySlots
	// StorageFactory builds every storage of the server (nil: one that
	// never encrypts, for the tests).
	StorageFactory *storage.Factory
	// Addons is the addon registry: the routes under /api/v1/addons/{id}/
	// and the added addons of GET /auth/me (nil: none is added).
	Addons AddonRoutes
	// HashMaxMBps caps the reads of the background hash worker, in
	// megabytes a second (ORRBY_HASH_MAX_MBPS); 0: no cap (tests).
	HashMaxMBps int
	// Tools runs ffmpeg jobs: the Tools service, or the local ffmpeg (nil:
	// neither; ToolsAvailable is false). Its tokens open the files that
	// ToolsHandler serves on the internal listener.
	Tools *tools.Client
	// Tasks is the task queue (internal/tasks, #228), shared with the kinds
	// that register on it; nil: a queue of one task at a time (tests).
	Tasks *tasks.Queue
	// Restore is the restore of a server backup at setup (setup_restore.go).
	Restore RestoreOptions
}

// HeavySlots hands out the heavy-job slots (*scheduler.Slots).
type HeavySlots interface {
	// Acquire waits for a free slot, or for ctx to end; release gives it
	// back.
	Acquire(ctx context.Context) (release func(), err error)
}

// Server serves the /api/v1 endpoints.
type Server struct {
	// #279: loopback is the handler Handler built last (webdav.go, loopbackHandler).
	loopback atomic.Pointer[http.Handler]
	// confirmRoutes is the /api/v1 router, where requireRecentConfirm finds
	// the route of a request before it runs (#329); set by routes.
	confirmRoutes atomic.Pointer[chi.Router]

	logger *slog.Logger
	db     *sql.DB
	q      *store.Queries
	// tools runs the ffmpeg jobs (nil: none); see tools.go.
	tools *tools.Client
	// tasks is the task queue (tasks.go).
	tasks *tasks.Queue
	// toolsRefusals bounds the log of the internal listener's refusals.
	toolsRefusals refusalLog
	// chunkOverride, when above 0, replaces purgeChunk for this server (tests).
	chunkOverride int
	// envBaseURL is ORRBY_BASE_URL (Options.BaseURL); savedBase the address
	// saved in Administration > Security, nil when none. baseURL() is the
	// one in effect, read on each request (#95, base_url.go); baseMu orders
	// its writers, so savedBase follows the order of their transactions.
	envBaseURL string
	savedBase  atomic.Pointer[string]
	baseMu     sync.Mutex
	mountsDir  string
	mounts     space.Mounts
	// listScans gates the folder scans listings ask for.
	listScans listScans
	// openMount returns an open mounted space (tests hand their own).
	openMount func(spaceID int64) (space.Space, error)
	trusted   []netip.Prefix
	params    auth.Params
	// dummyHash is verified against when the user does not exist, so a login
	// takes the same time either way.
	dummyHash string
	storage   storage.Storage
	// blobs is storage as a holder: the same object, to swap or describe it.
	blobs   *storage.Holder
	dataDir string
	// backupDir is the folder of the automatic server backups, deleteHold
	// holds the storage's deletes while one is written, backups runs one
	// at a time (backup_*.go, admin_backup.go).
	backupDir  string
	deleteHold deleteHold
	backups    backupRunner
	// version and schemaVersion are reported by GET /admin/about.
	version       string
	schemaVersion int64
	// updates and install: the check for a new version (updates.go).
	updates UpdateChecker
	install string
	// diskStats measures a disk (total and free bytes) for the home page;
	// nil is statfs (tests hand their own).
	diskStats func(path string) (total, free uint64, err error)
	// previews is the state of the preview worker (previews.go).
	previews *previewState
	// hashes is the state of the content hash worker (hashes.go).
	hashes     *hashState
	heavySlots HeavySlots
	// archiveSlots bounds the archive listings running at once (archive.go).
	archiveSlots chan struct{}
	// archiveUsers bounds those of each account (archive.go).
	archiveUsers archiveUsers
	// zipSlots and zipUsers bound the zips made at once (zip.go).
	zipSlots   chan struct{}
	zipUsers   archiveUsers
	zipTickets zipTickets // zip_ticket.go
	// exports are the accounts whose GET /account/export is being sent
	// (account_export.go).
	exports exportLocks
	// imports holds the passphrases of the imports of POST /account/import
	// (account_import.go), in memory only.
	imports       importState
	secretKeyPath string
	uploadDir     string
	uploads       uploadState // upload.go
	orphans       orphanState // orphans.go
	secrets       *secrets.Store
	// loginSalt keys the network keys of known logins, once read
	// (knownLoginSalt).
	loginSalt atomic.Pointer[[]byte]
	// searchCursors seals the cursors of GET /search (searchcursor.go).
	searchCursors searchCursorSealer
	// searchScans keeps the last 2-character scans (searchscan.go).
	searchScans searchScanCache
	// searchGate bounds the searches in flight (searchgate.go).
	searchGate searchGate
	// searchers returns the added addons that answer searches (search.go);
	// nil: none.
	searchers func() []Searcher
	// addons serves /api/v1/addons/{id}/* (addons_route.go); nil: none.
	addons AddonRoutes
	// linking lists the added addons that link to files (links.go), when
	// the registry offers it (AddonLinks); nil: none.
	linking func() []LinkingAddon
	// linkCalls counts, per addon id, the LinkedObjects calls still running
	// (*atomic.Int32): askLinked stops asking an addon that keeps too many
	// (linkCallsMax), so one that ignores its context cannot pile up
	// goroutines.
	linkCalls sync.Map
	// verifyPassword is auth.VerifyPassword; tests replace it.
	verifyPassword func(ctx context.Context, password, hash string) (bool, error)
	// hashPassword is auth.HashPassword for the links' passwords; tests
	// replace it to see whether a request hashed.
	hashPassword func(ctx context.Context, password string, p auth.Params) (string, error)

	loginByUser *auth.Limiter // per (client IP, username)
	// The directory and SSO sign-ins (#303, directory.go): the registry's
	// directory addons, the SSO sign-ins in flight, the SSO routes' limit
	// per address, and the directory's password rule as the ldap addon
	// last reported it.
	dirAddons  DirectoryAddons
	ssoPending *directory.PendingStore
	ssoByIP    *auth.Limiter
	// ssoCallbackByIP counts the SSO callbacks per address, as ssoByIP the
	// starts.
	ssoCallbackByIP *auth.Limiter
	// ssoInfoByIP counts GET /auth/sso per address.
	ssoInfoByIP *auth.Limiter
	dirPolicy   atomic.Pointer[addon.PasswordPolicy]
	// dirHeld is the sync the brake held, applied only by an administrator;
	// dirDown: the directory did not answer the last sign-in it was asked.
	dirHeld     directory.HeldStore
	dirDown     atomic.Bool
	loginByIP   *auth.Limiter
	loginByName *auth.Limiter // per username, from any address
	// loginOKByIP and loginOKByName count successful logins.
	loginOKByIP   *auth.Limiter
	loginOKByName *auth.Limiter
	setupByIP     *auth.Limiter
	// setupCodeByIP counts wrong setup codes.
	setupCodeByIP *auth.Limiter
	// The two-step sign-in limits (twofactor.go): wrong codes per address,
	// per account and place over 15 minutes and over a day, and wrong
	// passwords of the account routes per account.
	twoFactorByIP     *auth.Limiter
	twoFactorByKey    *auth.Limiter
	twoFactorByKeyDay *auth.Limiter
	reauthBySession   *auth.Limiter
	reauthByUser      *auth.Limiter
	// passwordCheckedHook, for tests only, runs in POST /account/password
	// between the check of the current password and the transaction.
	passwordCheckedHook func()
	// linkBeforeTxHook, for tests only, runs in finishSSOLink before the
	// transaction that reads the session again.
	linkBeforeTxHook func()
	// challenges are the sign-ins waiting for their code.
	challenges challenges
	// gate keeps the requests in flight per account: ending a session or
	// changing an account cancels those its old state let in (#329).
	gate *inflight.Gate
	// deletions are the deletions of accounts under way (#329).
	deletions userDeletions
	// testHookDeleteBetween, set by tests only, runs between the two
	// transactions of deleteUser.
	testHookDeleteBetween func()
	// testHookBackupModeRead, set by tests only, runs in backupModeOf
	// between the reads of the schedule and of the passphrase.
	testHookBackupModeRead func()
	// testHookVaultResetJudged, set by tests only, runs once a vault reset
	// is judged on the vault's state, before the request is asked whether
	// it ended.
	testHookVaultResetJudged func()
	// storageTestByIP counts S3 tests and checkups (storage_admin.go).
	storageTestByIP *auth.Limiter
	// linkPassByLink, linkPassByNetLink and linkPassByIP count the wrong
	// passwords of share links (sharelinks_public.go), per link, per
	// (network, link) and per address.
	linkPassByLink    *auth.Limiter
	linkPassByNetLink *auth.Limiter
	linkPassByIP      *auth.Limiter
	linkPassOKByIP    *auth.Limiter
	linkZipByIP       *auth.Limiter
	// linkListByIP counts the folder listings of share links per address.
	linkListByIP *auth.Limiter
	// dropByLink, dropByNetLink and dropByIP count the uploads drop links'
	// visitors start, per link, per (network, link) and per address
	// (drop.go).
	dropByLink    *auth.Limiter
	dropByNetLink *auth.Limiter
	dropByIP      *auth.Limiter
	// tus is the tus handler of /upload, which the drop links' uploads
	// share (drop.go); nil when uploads are unavailable.
	tus http.Handler
	// linkZipSlots and linkZipUsers bound the zips of share links, apart
	// from the accounts' (sharelinks_public.go); linkZipUsers is per link.
	linkZipSlots chan struct{}
	linkZipUsers archiveUsers
	// ticketFallback keys the download tickets while the vault is locked.
	ticketFallback []byte
	// storageTestSlots holds one token per S3 test or checkup running, for
	// the whole server (storageTestMaxRunning).
	storageTestSlots chan struct{}

	// checker runs the checkup and the S3 tests; tests replace its parts.
	checker checkup.Checker
	// newS3 builds the S3 storage (storage.NewS3); tests serve a local one.
	newS3 func(storage.S3Config) (storage.Storage, error)
	// factory builds every storage (Options.StorageFactory).
	factory *storage.Factory
	// lookupIP resolves an S3 endpoint's host (endpointAllowed).
	lookupIP func(ctx context.Context, host string) ([]netip.Addr, error)
	// hostCookiesSince is the first start of the version that names the
	// cookies __Host- over https (Unix seconds, #329): see
	// adoptLegacySession.
	hostCookiesSince int64
	// putSecretTx is secrets.Store.PutTx; tests make it fail.
	putSecretTx func(ctx context.Context, tx *sql.Tx, name string, value secrets.Value) error
	// resetVault is secrets.Store.Reset; tests make it fail.
	resetVault func(ctx context.Context) error
	// storageMu orders the changes of the storage keys and the vault reset.
	// It is never held during an S3 test.
	storageMu sync.Mutex
	// mover is the engine of the storage move (storage_move.go); nil: the
	// move's routes answer 503 and its loop only waits.
	mover storageMover
	// filesCrypt is the encryption of the files (1.12.0, files_crypt_host.go).
	filesCrypt *filesCrypt
	// moveThroughput measures the rate of an S3 target for the move's
	// check (storage.ProbeThroughput); nil: no rate.
	moveThroughput func(ctx context.Context, cfg storage.S3Config, size int64) (float64, error)
	// testHookMoveJudged runs between the start's judgement without a lock
	// and the one under storageMu; testHookHistoryCap replaces the cap of
	// the old versions of a storage kind (tests).
	testHookMoveJudged func()
	testHookHistoryCap func(kind string) int64
	// testHookDownloadSettled, set by tests only, runs when a restore
	// download is over and restore.mu is released (runDownload).
	testHookDownloadSettled func()
	// proxyPeers counts the peers outside ORRBY_TRUSTED_PROXIES that sent
	// proxy headers (proxy.trusted in the checkup).
	proxyPeers proxyPeers

	// setupCode is the code the setup routes require (auth.NewSetupCode), ""
	// once setup is done. setupCodeAt is when it was printed (drawn, until
	// PrintSetupCode), then when a right code was last sent or a restore
	// download last ended: the code expires an hour after it; expiredSetupCode
	// is the one it replaced when it expired (renewSetupCode), so a late
	// request with it still hears
	// "expired". printSetupCode is Options.PrintSetupCode. setupMu also orders
	// the log lines: the last one printed is always the code in force.
	setupMu          sync.Mutex
	setupCode        string
	setupCodeAt      time.Time
	expiredSetupCode string
	printSetupCode   func(code string)

	// xffWarning logs the ORRBY_TRUSTED_PROXIES hint once (one server per
	// process).
	xffWarning sync.Once

	now func() time.Time

	// history keeps the version history within its limits (#201): Enable,
	// Disable, Erase, the hourly purge; see history_keep.go.
	history *history.Keeper

	// life bounds the computations kept running after their request (the
	// memos below); Close ends it.
	life *lifetime
	// homeMemo keeps the answers of GET /home a short while.
	homeMemo homeMemo
	// storageMemo keeps the answers of the Storage page (storage_report.go);
	// storageBudget bounds the reading of one of them (0: storageBudgetDefault).
	storageMemo storageMemo
	// blobRetry: a retry of the queue of deletes is set (blobs.go).
	blobRetry     atomic.Bool
	storageBudget time.Duration
	// usedBytesWait is how long a request that lists spaces waits for their
	// passes (0: usedBytesPatience); tests that need the figure wait longer.
	usedBytesWait time.Duration
	// storageQueued is when the Storage page last queued each space's files
	// worth hashing.
	storageQueued storageQueueTimes
	// diskProbe runs the home page's statfs, one at a time.
	diskProbe diskProbe
	// homeTimeout bounds one computation of GET /home, diskTimeout the wait
	// for statfs (homeComputeTimeout and homeDiskTimeout when zero).
	homeTimeout, diskTimeout time.Duration

	// apiTokenFailByIP counts the wrong API tokens per address (#276).
	apiTokenFailByIP *auth.Limiter
	// calDAVByToken counts the calendar sync's requests per token (#68).
	calDAVByToken *auth.Limiter

	// restore is the restore of a server backup at setup (setup_restore.go).
	restore restoreState
}

// NewServer returns the API server.
func NewServer(o Options) (*Server, error) {
	if o.PasswordParams == (auth.Params{}) {
		o.PasswordParams = auth.DefaultParams
	}
	dummy, err := auth.HashPassword(context.Background(), "orrby-dummy-password", o.PasswordParams)
	if err != nil {
		return nil, err
	}
	blobs, ok := o.Storage.(*storage.Holder)
	if !ok {
		blobs = storage.NewHolder(o.Storage, storage.Status{Kind: storage.KindLocal, State: storage.StateReady})
	}
	q := store.New(o.DB)
	done, err := isSetupDone(context.Background(), q)
	if err != nil {
		return nil, fmt.Errorf("api: read setup state: %w", err)
	}
	var setupCode string
	if !done {
		if setupCode, err = auth.NewSetupCode(); err != nil {
			return nil, err
		}
	}
	since, err := recordHostCookiesSince(context.Background(), o.DB, time.Now().Unix())
	if err != nil {
		return nil, fmt.Errorf("api: record the first start of the __Host- cookies: %w", err)
	}
	var mounts space.Mounts = noMounts{}
	if o.Mounts != nil {
		mounts = o.Mounts
	}
	srv := &Server{
		logger:            o.Logger,
		db:                o.DB,
		gate:              inflight.New(),
		q:                 q,
		envBaseURL:        o.BaseURL,
		mountsDir:         o.MountsDir,
		mounts:            mounts,
		openMount:         openMountOf(mounts),
		trusted:           o.TrustedProxies,
		params:            o.PasswordParams,
		storage:           blobs,
		blobs:             blobs,
		dataDir:           o.DataDir,
		backupDir:         backupDirOf(o.BackupDir, o.DataDir),
		version:           o.Version,
		schemaVersion:     o.SchemaVersion,
		updates:           o.Updates,
		install:           update.InstallKind(o.Install),
		previews:          newPreviewState(o.DataDir, o.MemoryTotal),
		hashes:            newHashState(o.HashMaxMBps),
		heavySlots:        o.HeavySlots,
		archiveSlots:      make(chan struct{}, maxArchiveListings),
		zipSlots:          make(chan struct{}, maxZips),
		addons:            o.Addons,
		tools:             o.Tools,
		tasks:             o.Tasks,
		secretKeyPath:     o.SecretKeyPath,
		uploadDir:         o.UploadDir,
		secrets:           o.Secrets,
		dummyHash:         dummy,
		verifyPassword:    auth.VerifyPassword,
		hashPassword:      auth.HashPassword,
		loginByUser:       auth.NewLimiter(loginMaxPerUser, loginWindow, limiterMaxKeys),
		loginByIP:         auth.NewLimiter(loginMaxPerIP, loginWindow, limiterMaxKeys),
		apiTokenFailByIP:  auth.NewLimiter(apiTokenFailMaxPerIP, loginWindow, limiterMaxKeys),
		calDAVByToken:     auth.NewLimiter(calDAVMaxPerToken, calDAVWindow, limiterMaxKeys),
		loginByName:       auth.NewLimiter(loginMaxPerName, loginWindow, limiterMaxKeys),
		loginOKByIP:       auth.NewLimiter(loginOKMax, loginWindow, limiterMaxKeys),
		loginOKByName:     auth.NewLimiter(loginOKMax, loginWindow, limiterMaxKeys),
		setupByIP:         auth.NewLimiter(setupMaxPerIP, setupWindow, limiterMaxKeys),
		setupCodeByIP:     auth.NewLimiter(setupCodeMaxPerIP, setupWindow, limiterMaxKeys),
		storageTestByIP:   auth.NewLimiter(storageTestMaxPerIP, setupWindow, limiterMaxKeys),
		linkPassByLink:    auth.NewLimiter(linkPasswordMaxPerLink, linkPasswordWindow, limiterMaxKeys),
		linkPassByNetLink: auth.NewLimiter(linkPasswordMaxPerNetLink, linkPasswordWindow, limiterMaxKeys),
		linkPassByIP:      auth.NewLimiter(linkPasswordMaxPerIP, linkPasswordWindow, limiterMaxKeys),
		linkPassOKByIP:    auth.NewLimiter(linkPasswordOKMax, linkPasswordWindow, limiterMaxKeys),
		linkZipByIP:       auth.NewLimiter(linkZipMaxPerIP, linkZipWindow, limiterMaxKeys),
		linkListByIP:      auth.NewLimiter(linkListMaxPerIP, linkListWindow, limiterMaxKeys),
		dropByLink:        auth.NewLimiter(dropMaxPerLink, dropWindow, limiterMaxKeys),
		dropByNetLink:     auth.NewLimiter(dropMaxPerNetLink, dropWindow, limiterMaxKeys),
		dropByIP:          auth.NewLimiter(dropMaxPerIP, dropWindow, limiterMaxKeys),
		linkZipSlots:      make(chan struct{}, maxLinkZips),
		ticketFallback:    []byte(rand.Text()),
		twoFactorByIP:     auth.NewLimiter(twoFactorMaxPerIP, twoFactorWindow, limiterMaxKeys),
		twoFactorByKey:    auth.NewLimiter(twoFactorMaxPerKey, twoFactorWindow, limiterMaxKeys),
		twoFactorByKeyDay: auth.NewLimiter(twoFactorMaxPerKeyDay, twoFactorDayWindow, limiterMaxKeys),
		reauthBySession:   auth.NewLimiter(reauthMaxPerSession, twoFactorWindow, limiterMaxKeys),
		reauthByUser:      auth.NewLimiter(reauthMaxPerUser, reauthUserWindow, limiterMaxKeys),
		storageTestSlots:  make(chan struct{}, storageTestMaxRunning),
		setupCode:         setupCode,
		setupCodeAt:       time.Now(),
		printSetupCode:    o.PrintSetupCode,
		now:               time.Now,
		checker:           checkup.Checker{TestS3: storage.TestS3},
		factory:           o.StorageFactory,
		lookupIP:          lookupIP,
		hostCookiesSince:  since,
	}
	if srv.factory == nil {
		srv.factory = storage.NewFactory(storage.NewCrypt())
	}
	srv.newS3 = func(c storage.S3Config) (storage.Storage, error) { return srv.factory.S3(c) }
	if srv.tasks == nil {
		srv.tasks = tasks.New(tasks.Options{DB: o.DB, Logger: srv.logger, Limit: 1, Slots: o.HeavySlots})
	}
	// The core's own kind: the import of a whole archive (account_import.go).
	if err := srv.tasks.Register(importKind{s: srv}); err != nil {
		srv.logger.Error("register the import of an archive", "error", err.Error())
	}
	// And the copy of files and folders too large for a request (files_copy_task.go).
	if err := srv.tasks.Register(copyKind{s: srv}); err != nil {
		srv.logger.Error("register the copy of files", "error", err.Error())
	}
	// The engine of the storage move (storage_move_engine.go): its loop runs
	// with the core tasks (StorageMoveLoop); with no move ever opened it only
	// reads the open move once a minute, so the server works as 1.9.0 did.
	srv.mover = newEngineMover(srv)
	// The engine of the encryption of the files (files_crypt_host.go): its
	// loop runs with the core tasks (FilesCryptLoop), Boot first.
	srv.filesCrypt = newFilesCrypt(srv)
	// The rate of an S3 target, for the check's estimate: a 16 MiB put,
	// deleted at once. Without it, no estimate for an S3 target.
	srv.moveThroughput = storage.ProbeThroughput
	if err := srv.loadBaseURL(context.Background()); err != nil {
		return nil, fmt.Errorf("api: read Orrby's saved address: %w", err)
	}
	srv.life = newLifetime()
	srv.initRestore(o.Restore, done)
	srv.history = srv.newHistoryKeeper()
	srv.homeMemo.life, srv.storageMemo.life = srv.life, srv.life
	if l, ok := o.Addons.(AddonLinks); ok {
		srv.linking = l.Linking
	}
	if a, ok := o.Addons.(AddonSearch); ok {
		srv.searchers = a.Searchers
	}
	if d, ok := o.Addons.(DirectoryAddons); ok {
		srv.dirAddons = d
	}
	srv.ssoPending = directory.NewPendingStore(func() time.Time { return srv.now() })
	srv.ssoByIP = auth.NewLimiter(ssoMaxPerIP, loginWindow, limiterMaxKeys)
	srv.ssoCallbackByIP = auth.NewLimiter(ssoMaxPerIP, loginWindow, limiterMaxKeys)
	srv.ssoInfoByIP = auth.NewLimiter(ssoInfoMaxPerIP, loginWindow, limiterMaxKeys)
	if o.Secrets != nil {
		srv.putSecretTx, srv.resetVault = o.Secrets.PutTx, o.Secrets.Reset
	}
	return srv, nil
}

// lookupIP resolves host with the system resolver.
func lookupIP(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// Handler returns the full HTTP handler: the API endpoints, the health check
// and the built frontend.
func (s *Server) Handler(frontend fs.FS) http.Handler {
	return newRouter(s.logger, frontend, s)
}

func (s *Server) routes(r chi.Router) {
	r.Use(s.noteProxyPeer)
	r.Use(s.noteClientIP)
	r.Use(s.loadSession)
	// #329: the sensitive writes ask a recent confirmation (confirm.go).
	s.confirmRoutes.Store(&r)
	r.Use(s.requireRecentConfirm)

	r.Get("/setup/status", s.setupStatus)
	r.Post("/setup/verify-code", s.setupVerifyCode)
	r.Get("/setup/mounts", s.setupMounts)
	r.Post("/setup/test-storage", s.setupTestStorage)
	r.Post("/setup/checkup", s.setupCheckup)
	r.Post("/setup", s.setup)
	s.setupRestoreRoutes(r)

	r.Post("/auth/login", s.login)
	r.Post("/auth/logout", s.logout)
	r.Post("/auth/login/2fa", s.loginCode)
	// #303: single sign-on, public (an addon's router is behind a session).
	r.Get("/auth/sso", s.ssoInfo)
	r.Get("/auth/sso/start", s.ssoStart)
	r.Get("/auth/sso/callback", s.ssoCallback)
	r.With(s.requireUser).Get("/auth/me", s.me)
	// #329: the confirmed mode (confirm.go).
	r.With(s.requireUser).Post("/auth/confirm", s.confirmSession)
	r.With(s.requireUser).Post("/auth/confirm/sso", s.startSSOConfirm)
	r.Group(func(r chi.Router) {
		r.Use(s.requireUser)
		r.Get("/auth/2fa", s.twoFactorStatus)
		r.Post("/auth/2fa/setup", s.twoFactorSetup)
		r.Post("/auth/2fa/enable", s.twoFactorEnable)
		r.Post("/auth/2fa/recovery-codes", s.twoFactorRecoveryCodes)
		r.Post("/auth/2fa/disable", s.twoFactorDisable)
	})

	// #275: the password rules (read before any session: the setup and the
	// sign-in) and one's own password.
	r.Get("/auth/password-rules", s.getPasswordRules)
	r.With(s.requireUser).Post("/account/password", s.changeOwnPassword)
	// Everything one owns in one archive (account_export.go).
	r.With(s.requireUser, s.requireStorage).Get("/account/export", s.accountExport)
	r.With(s.requireUser, s.requireStorage).Post("/account/import", s.accountImport)
	r.With(s.requireUser, s.requireStorage).Post("/account/export", s.accountExportEncrypted)
	// v0.7: one's SSO identity, linked from the account page (sso_link.go).
	s.accountSSORoutes(r)

	// The home page reads the database only: it answers while the storage is down.
	r.With(s.requireUser).Get("/home", s.home)

	// v0.2 routes that read the database only, like the home page: they
	// answer while the storage is down. Registered once here (#113); each
	// feature issue fills its handler.
	r.Group(func(r chi.Router) {
		r.Use(s.requireUser)
		r.Get("/search", s.search)
		r.Get("/favorites", s.listFavorites)
		r.Put("/favorites/{nodeId}", s.putFavorite)
		r.Delete("/favorites/{nodeId}", s.deleteFavorite)
		r.Get("/recent", s.listRecent)
		r.Get("/nodes/{id}/links", s.nodeLinks)
		// Second wave (#133): the Storage page and the home layout.
		r.Get("/storage/report", s.storageReport)
		r.Get("/storage/folders/{id}", s.storageFolder)
		r.Get("/storage/duplicates", s.storageDuplicates)
		r.Put("/home/layout", s.putHomeLayout)
		// The task queue (#228): the caller's own tasks.
		r.Get("/tasks", s.listTasks)
		r.Post("/tasks/{id}/cancel", s.cancelTask)
		r.Post("/tasks/{id}/retry", s.retryTask)
		// v0.5 contract wave: share and drop links, the owner's side (#245, #246).
		s.shareLinkRoutes(r)
	})

	// #273: per-folder permissions and effective access (node_access.go,
	// principals.go). A token never changes them (403 token_not_allowed).
	r.Group(func(r chi.Router) {
		r.Use(s.requireUser)
		r.Get("/nodes/{id}/access", s.getNodeAccess)
		r.Put("/nodes/{id}/access", s.forgetScans(s.putNodeAccess))
		r.Get("/nodes/{id}/access/explain", s.explainNodeAccess)
		r.Get("/principals", s.listPrincipals)
	})
	// The visitor's side of the links: no session, the link's token
	// (sharelinks.go).
	s.publicLinkRoutes(r)

	// The addons' own APIs (addons_route.go), mounted once: the registry
	// says at each request whether the addon runs (404 when it is not
	// added, 503 when it is in error).
	r.With(s.requireUser).Handle("/addons/{id}/*", http.HandlerFunc(s.serveAddon))

	// Files (files.go) need a session; uploads (upload.go) check it in the
	// tus handler's own hooks.
	r.Group(func(r chi.Router) {
		r.Use(s.requireUser)
		r.Use(s.requireStorage)
		s.filesRoutes(r)
		r.Get("/nodes/{id}/related", s.nodeRelated)
		r.Get("/nodes/{id}/archive", s.nodeArchive)
		r.Post("/zip", s.zipPrepare)
		r.Post("/nodes/copy", s.copyNodes)
	})
	// The link of a zip planned by POST /zip: its token is bound to the
	// session, and without one the answer is 404 like a wrong token's.
	r.With(s.requireStorage).Get("/zip/{token}", s.zipDownload)
	s.uploadRoutes(r)

	r.Route("/admin", func(r chi.Router) {
		r.Use(s.requireAdmin)
		r.Get("/users", s.listUsers)
		r.Post("/users", s.createUser)
		r.Patch("/users/{id}", s.forgetScans(s.updateUser))
		r.Delete("/users/{id}", s.forgetScans(s.deleteUser))
		r.Post("/checkup", s.adminCheckup)
		r.Get("/about", s.adminAbout)
		r.Get("/settings", s.getAdminSettings)
		r.Patch("/settings", s.patchAdminSettings)
		// #95: Orrby's address (base_url.go).
		r.Put("/base-url", s.putBaseURL)
		r.Get("/storage", s.adminStorage)
		r.Put("/storage/s3/keys", s.adminS3Keys)
		r.Post("/storage/vault/reset", s.adminVaultReset)
		// 1.10.0: the move of the storage (storage_move_routes.go).
		s.storageMoveRoutes(r)
		// 1.12.0: the encryption of the files (files_crypt.go).
		s.filesCryptRoutes(r)
		s.mountRoutes(r)
		r.Get("/addons", s.listAddons)
		r.Get("/addons/{id}/impact", s.addonImpact)
		// #78: who can use a component that serves people.
		r.Get("/addons/{id}/access", s.getAddonAccess)
		r.Put("/addons/{id}/access", s.putAddonAccess)
		r.Get("/addons/{id}/access/preview", s.previewAddonAccess)
		r.Get("/users/{id}/addons", s.userAddons)
		// 1.9.0: what the account shares, before it is deleted.
		r.Get("/users/{id}/shares", s.userShares)
		r.Get("/addons/{id}/settings", s.addonSettings)
		r.Put("/addons/{id}/settings", s.saveAddonSettings)
		r.Post("/addons/apply", s.applyAddons)
		r.Get("/links", s.adminListLinks)
		r.Post("/links/{id}/disable", s.adminDisableLink)

		// #274
		r.Get("/quotas", s.getAdminQuotas)
		r.Patch("/quotas", s.patchAdminQuotas)
		r.Get("/file-types", s.getAdminFileTypes)
		r.Put("/file-types", s.putAdminFileTypes)
		// #275
		r.Get("/password-rules", s.getAdminPasswordRules)
		r.Patch("/password-rules", s.patchPasswordRules)
		// #272
		r.Get("/groups", s.listGroups)
		r.Post("/groups", s.forgetScans(s.createGroup))
		r.Get("/groups/{id}", s.getGroup)
		r.Patch("/groups/{id}", s.forgetScans(s.updateGroup))
		r.Delete("/groups/{id}", s.forgetScans(s.deleteGroup))
		r.Get("/spaces", s.listTeamSpaces)
		r.Post("/spaces", s.forgetScans(s.createTeamSpace))
		r.Patch("/spaces/{id}", s.forgetScans(s.updateTeamSpace))
		r.Delete("/spaces/{id}", s.forgetScans(s.deleteTeamSpace))
		r.Post("/spaces/{id}/restore", s.forgetScans(s.restoreTeamSpace))
		// #276
		s.adminTokenRoutes(r)
		// #277: the audit log (audit_routes.go).
		s.auditRoutes(r)
		// #273: a person's effective access in a space (node_access.go).
		r.Get("/users/{id}/access", s.adminUserAccess)
		// #278: the overview of the server (admin_overview.go).
		r.Get("/overview", s.adminOverview)
		// #23: the backup of the server (admin_backup.go).
		s.adminBackupRoutes(r)
		// #303: the directory's name conflicts, "To link" (directory.go).
		s.directoryRoutes(r)
	})

	// #276: the caller's own API tokens (never reached with a token).
	s.accountTokenRoutes(r)
}

// CleanSessions deletes expired sessions and known logins older than
// knownLoginMaxAge now and then every interval, until ctx is done.
func (s *Server) CleanSessions(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.CleanSessionsOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// CleanSessionsOnce deletes expired sessions and known logins older than
// knownLoginMaxAge (one run of the scheduler's hourly task).
func (s *Server) CleanSessionsOnce(ctx context.Context) {
	s.deleteExpiredSessions(ctx)
	s.deleteOldKnownLogins(ctx)
	s.purgeAPITokens(ctx) // #276
	s.purgeAuditLog(ctx)  // #277
}

func (s *Server) deleteExpiredSessions(ctx context.Context) {
	n, err := s.q.DeleteExpiredSessions(ctx, s.now().Unix())
	switch {
	case err != nil && ctx.Err() == nil:
		s.logger.Error("delete expired sessions", "error", err.Error())
	case n > 0:
		s.logger.Info("deleted expired sessions", "count", n)
	}
}

// hashFailed answers a failed password hash: 503 busy for auth.ErrBusy,
// otherwise 500.
func (s *Server) hashFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, auth.ErrBusy) {
		writeBusy(w)
		return
	}
	s.internalError(w, r, err)
}

// endedError is the answer to a request that a change of its account
// ended (#329): 403 forbidden when it was let in as an administrator and
// the role was withdrawn (the session lives on), 401 otherwise.
func endedError(cause error) *apiError {
	if errors.Is(cause, inflight.ErrAdminWithdrawn) {
		return &apiError{status: http.StatusForbidden, code: "forbidden", message: "Only administrators can do this."}
	}
	return &apiError{status: http.StatusUnauthorized, code: "unauthenticated",
		message: "This session has ended or changed: sign in again."}
}

// internalError logs err and answers 500 without details, or 503
// storage_unavailable when the storage could not serve (storage.ErrUnavailable).
func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	// The session that let the request in ended, or its account changed,
	// while it ran (#329): nothing it wrote was kept.
	if cause := inflight.Cause(r.Context()); cause != nil {
		ae := endedError(cause)
		writeError(w, ae.status, ae.code, ae.message)
		return
	}
	// An encrypted object that cannot be read (1.12.0, blobs.go).
	if s.writeFileCryptError(w, r, err) {
		return
	}
	if errors.Is(err, storage.ErrUnavailable) {
		s.logger.WarnContext(r.Context(), "storage unavailable",
			slog.String("request_id", middleware.GetReqID(r.Context())),
			slog.String("path", redactPath(r.URL.Path)),
			slog.String("error", err.Error()))
		writeStorageUnavailable(w)
		return
	}
	s.logger.ErrorContext(r.Context(), "request failed",
		slog.String("request_id", middleware.GetReqID(r.Context())),
		slog.String("path", redactPath(r.URL.Path)),
		slog.String("error", err.Error()))
	writeError(w, http.StatusInternalServerError, "internal", "Something went wrong on the server.")
}

func (s *Server) clientIP(r *http.Request) string {
	xff := r.Header.Values("X-Forwarded-For")
	if len(xff) > 0 {
		if peer, ok := peerAddr(r.RemoteAddr); ok && !isTrusted(peer, s.trusted) {
			s.xffWarning.Do(func() {
				s.logger.Warn("X-Forwarded-For from a peer that is not a trusted proxy is ignored; "+
					"if Orrby runs behind a reverse proxy, set ORRBY_TRUSTED_PROXIES to its address, "+
					"otherwise all clients share the proxy's address and its rate limits",
					"peer", peer.String())
			})
		}
	}
	return clientIP(r.RemoteAddr, xff, s.trusted)
}

// limitIP is the rate-limit key for a client address. An IPv6 client counts
// as its whole /64, since one host commonly holds a /64 and can pick any
// address in it. IPv4 addresses are kept as they are.
func limitIP(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is6() {
		return ip
	}
	p, err := a.Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}

// limitNet is the key of a client's network, for the limits of one target
// that every client shares (a link, the table of SSO sign-ins in flight):
// an IPv6 client counts as its whole /48, since one home line or site
// commonly gets a /56 or a /48 (256 to 65 536 /64) and would otherwise
// count as that many clients. IPv4 addresses are kept as they are.
func limitNet(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is6() {
		return ip
	}
	p, err := a.Prefix(48)
	if err != nil {
		return ip
	}
	return p.String()
}

// netTargetKey is the key of one network (limitNet) on one target, such
// as a link's id.
func netTargetKey(network string, id int64) string {
	return network + " " + strconv.FormatInt(id, 10)
}

// limitHit is one attempt to count in a limiter; hitAll fills in attempt.
type limitHit struct {
	l       *auth.Limiter
	key     string
	attempt *auth.Attempt
}

// hitAll counts the attempt in every limiter, keeping each count in
// hits[i].attempt so it can be given back. If one refuses, the attempts
// already counted are given back, and hitAll returns how long to wait.
func hitAll(hits []limitHit) (bool, time.Duration) {
	for i := range hits {
		a, ok, wait := hits[i].l.Take(hits[i].key)
		if !ok {
			undoAll(hits[:i])
			return false, wait
		}
		hits[i].attempt = a
	}
	return true, 0
}

// undoAll gives back the attempts hitAll counted, each to the window it was
// counted in.
func undoAll(hits []limitHit) {
	for _, h := range hits {
		h.attempt.Undo()
	}
}

// withTx runs fn in a write transaction (BEGIN IMMEDIATE, see db.Open), so
// the checks fn makes still hold when it writes.
func (s *Server) withTx(ctx context.Context, fn func(q *store.Queries) error) error {
	return s.withSQLTx(ctx, func(_ *sql.Tx, q *store.Queries) error { return fn(q) })
}

// withSQLTx is withTx for a function that also needs the transaction itself
// (secrets.Store.PutTx).
// The gate tracks it, so an account change may run in it (#329).
func (s *Server) withSQLTx(ctx context.Context, fn func(tx *sql.Tx, q *store.Queries) error) error {
	return s.gate.RunTx(ctx, s.db, func(tx *sql.Tx) error { return fn(tx, s.q.WithTx(tx)) })
}

// apiError is an expected refusal decided inside a transaction; the handler
// sends it as is.
type apiError struct {
	status  int
	code    string
	message string
	fields  map[string]string
	// retryAfter, when set, is sent as Retry-After (seconds).
	retryAfter string
	// details, when set, is sent as error.details (move_refused).
	details any
}

func (e *apiError) Error() string { return e.code }

func (s *Server) writeTxError(w http.ResponseWriter, r *http.Request, err error) {
	var taken *nameTakenError
	if errors.As(err, &taken) { // a move's refusal names the item there (#96)
		ae := taken.apiError()
		writeErrorBody(w, ae.status, errorDetail{Code: ae.code,
			Message: ae.message, Fields: ae.fields, Conflict: &taken.conflict})
		return
	}
	var ae *apiError
	if errors.As(err, &ae) {
		if ae.fields != nil {
			writeValidation(w, ae.message, ae.fields)
			return
		}
		if ae.retryAfter != "" {
			w.Header().Set("Retry-After", ae.retryAfter)
		}
		writeErrorBody(w, ae.status, errorDetail{Code: ae.code, Message: ae.message, Details: ae.details})
		return
	}
	s.internalError(w, r, err)
}

// userJSON is a user as the API shows it.
type userJSON struct {
	ID          int64   `json:"id"`
	Username    string  `json:"username"`
	IsAdmin     bool    `json:"isAdmin"`
	Source      string  `json:"source"`
	Disabled    bool    `json:"disabled"`
	QuotaBytes  *int64  `json:"quotaBytes"`
	UsedBytes   int64   `json:"usedBytes"`
	CreatedAt   string  `json:"createdAt"`
	LastLoginAt *string `json:"lastLoginAt"`
	// TwoFactor: two-step sign-in is on (twofactor.go).
	TwoFactor bool `json:"twoFactor"`
	// LinkPermission is the permission "Create links" (sharelinks.go).
	LinkPermission *linkPermissionJSON `json:"linkPermission,omitempty"`
	// v0.6, each set by the hook of its issue (fillUserTeams, admin.go), in
	// its own file: GroupIDs by #272 (admin_user_groups.go), Quota and
	// EffectiveQuota by #274 with its own JSON types (admin_user_quota.go),
	// PasswordChangeAsked by #275 (admin_user_password.go).
	GroupIDs            []int64 `json:"groupIds,omitempty"`
	Quota               any     `json:"quota,omitempty"`
	EffectiveQuota      any     `json:"effectiveQuota,omitempty"`
	PasswordChangeAsked bool    `json:"passwordChangeAsked,omitempty"`
	// v0.7 (#303): what the directory or the provider says, who disabled
	// the account, since when the directory no longer lists it, and a
	// temporary password to change (`orrby admin reset-password`).
	DisplayName           string `json:"displayName,omitempty"`
	Email                 string `json:"email,omitempty"`
	DisabledBy            string `json:"disabledBy,omitempty"`
	DirectoryMissingSince string `json:"directoryMissingSince,omitempty"`
	MustChangePassword    bool   `json:"mustChangePassword,omitempty"`
	// DirectoryKind (1.11.0): the kind of directory of a directory's
	// account ("ldap", "entra"), absent for any other.
	DirectoryKind string `json:"directoryKind,omitempty"`
}

func toUserJSON(u store.User, used int64) userJSON {
	j := userJSON{
		ID:        u.ID,
		Username:  u.Username,
		IsAdmin:   u.IsAdmin,
		Source:    u.Source,
		Disabled:  u.Disabled,
		UsedBytes: used,
		CreatedAt: isoTime(u.CreatedAt),

		DisplayName:        u.DisplayName.String,
		Email:              u.Email.String,
		MustChangePassword: u.MustChangePassword == 1,
	}
	if u.Disabled {
		j.DisabledBy = directory.ByAdmin
		if u.DisabledBy.String == directory.ByDirectory {
			j.DisabledBy = directory.ByDirectory
		}
	}
	if u.DirectoryMissingSince.Valid {
		j.DirectoryMissingSince = isoTime(u.DirectoryMissingSince.Int64)
	}
	if u.Source == directory.SourceLDAP {
		j.DirectoryKind = u.DirectoryKind
	}
	if u.QuotaBytes.Valid {
		j.QuotaBytes = &u.QuotaBytes.Int64
	}
	if u.LastLoginAt.Valid {
		t := isoTime(u.LastLoginAt.Int64)
		j.LastLoginAt = &t
	}
	return j
}

// userResponse is {"user": ...} for u, with its used bytes.
func (s *Server) userResponse(ctx context.Context, u store.User) (map[string]userJSON, error) {
	used, err := s.q.UsedBytes(ctx, sql.NullInt64{Int64: u.ID, Valid: true})
	if err != nil {
		return nil, err
	}
	j := toUserJSON(u, used)
	if j.TwoFactor, err = hasTwoFactor(ctx, s.q, u.ID); err != nil {
		return nil, err
	}
	perm, err := linkPermissionOf(ctx, s.q, u)
	if err != nil {
		return nil, err
	}
	j.LinkPermission = &perm
	if err := fillUserTeams(ctx, s.q, u, &j, false); err != nil {
		var soft *softFillError
		if !errors.As(err, &soft) {
			return nil, err
		}
		s.logger.ErrorContext(ctx, "password rule unreadable for the person's own view", "user_id", u.ID, "error", err.Error())
	}
	return map[string]userJSON{"user": j}, nil
}

func isoTime(unix int64) string {
	return time.Unix(unix, 0).UTC().Format(time.RFC3339)
}

// limitKey shortens a username for a rate-limit key, so huge usernames cannot
// bloat the limiter.
func limitKey(ip, username string) string {
	username = strings.ToLower(username)
	if len(username) > 64 {
		username = username[:64]
	}
	return ip + "\x00" + username
}
