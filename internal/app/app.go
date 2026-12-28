// Package app starts and stops Orrby: it opens the database, runs the core
// migrations, builds the services, starts the background tasks and the
// HTTP server, and on a stop shuts them down in order. cmd/orrby reads the
// configuration and calls Run.
package app

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addonhost"
	"github.com/quelquun667/orrby/internal/addons/all"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/control"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/sysmem"
	"github.com/quelquun667/orrby/internal/update"
	"github.com/quelquun667/orrby/web"
)

const (
	// shutdownGrace is how long running requests may finish on a stop.
	shutdownGrace = 15 * time.Second
	// handlersWait bounds the wait, once the connections are closed, for the
	// handlers still running (an upload being finished) before the database
	// closes.
	handlersWait = 15 * time.Second
	// tasksWait bounds the wait for the background tasks, once cancelled.
	// They stop at their next check of the context (a sweep between two
	// objects, a preview between two jobs): seconds, not minutes.
	tasksWait = 15 * time.Second
)

// Options are what Run needs from cmd/orrby.
type Options struct {
	Config  config.Config
	Logger  *slog.Logger
	Version string
	// Listener, when set, serves instead of listening on Config.Port
	// (tests). Run closes it.
	Listener net.Listener

	// For the tests of this package (not settable from outside): tasksWait
	// replaces the bound of the same name, and afterTasks runs once the
	// core's tasks are started, to add a task of its own to the scheduler.
	tasksWait  time.Duration
	afterTasks func(sched *scheduler.Scheduler, database *sql.DB)
	// addons replaces the compiled addons (all.Addons()) when not nil.
	addons []addon.Addon
	// startTimeout replaces addonhost.DefaultStartTimeout when not zero.
	startTimeout time.Duration
	// recover replaces serverbackup.Recover when not nil.
	recover func(dataDir string, logger *slog.Logger) (bool, error)
	// onRestart, when not nil, gets the function a finished restore calls
	// to restart Orrby (tests call it themselves).
	onRestart func(restart func())
	// listen, when not nil, gives the listener of each run (Listener is
	// closed by the run before).
	listen func() (net.Listener, error)
}

// ErrRestart is what Run returns when it stopped to start again in the same
// process: a restore at setup is done, and the next start puts it in place
// (serverbackup.Recover). Serve starts it again.
var ErrRestart = errors.New("app: restart to open the restored server")

// Serve runs Orrby until ctx ends (a signal), and starts it again in the
// same process each time a run asks it (ErrRestart): a signal always stops
// it for good.
func Serve(ctx context.Context, o Options) error {
	for {
		err := Run(ctx, o)
		if !errors.Is(err, ErrRestart) {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		o.Listener = nil // closed by the run that ended
	}
}

// Run runs Orrby until ctx ends (a signal), then stops it in order: the
// HTTP server (running requests get their grace time), the addons, the
// core's background tasks, the mounted spaces, and last the database. An
// error before or while serving stops it the same way.
//
// ctx is taken before the migration: a stop (docker stop) interrupts the
// copy taken before migrating cleanly instead of killing it half-written.
func Run(ctx context.Context, o Options) (err error) {
	cfg, logger := o.Config, o.Logger
	if err := config.PrepareDataDir(cfg.DataDir); err != nil {
		return err
	}
	if strings.HasPrefix(cfg.BaseURL, "https://") {
		logger.Info("ORRBY_BASE_URL is https: session cookies are Secure, so Orrby must be opened over https",
			"base_url", cfg.BaseURL)
	}

	// The steps below register their stop with defer: on a return, at any
	// point, what was started stops in the reverse order, so the database
	// closes last.

	// A restore made at setup is put in place (or an unfinished one
	// removed) before the database is opened: at every start.
	recoverRestore := o.recover
	if recoverRestore == nil {
		recoverRestore = serverbackup.Recover
	}
	restored, err := recoverRestore(cfg.DataDir, logger)
	if err != nil {
		return err
	}
	prepareServerBackupDir(cfg.BackupDir, cfg.DataDir, logger)

	// Read-only first: a database Orrby refuses is left as it was, before
	// Open switches it to WAL.
	backupDir := filepath.Join(cfg.DataDir, "backups")
	// The database copies a server backup takes there are removed: no
	// backup runs yet, so any one left comes from a stop in the middle of
	// one.
	if err := serverbackup.RemoveSnapshots(backupDir); err != nil {
		logger.Warn("remove the database copies left by a server backup", "folder", backupDir, "error", err.Error())
	}
	if err := db.CheckBeforeOpen(ctx, cfg.DBPath(), backupDir); err != nil {
		return err
	}
	database, err := db.Open(cfg.DBPath(), db.WithLogger(logger))
	if err != nil {
		return err
	}
	defer func() {
		if err := database.Close(); err != nil {
			logger.Error("close database", "error", err.Error())
		}
	}()
	// coreCopy is the copy taken before the core migrated at this start
	// (none without a migration): an update of the addons at the same start
	// reuses it.
	schemaVersion, coreCopy, err := db.MigrateCopy(ctx, database, backupDir, logger)
	if err != nil {
		return err
	}
	// Counted once the migrations succeeded: a copy taken before a failed
	// migration is reused only while this counter has not moved.
	boots, err := db.RecordBootOf(ctx, database, o.Version)
	if err != nil {
		return err
	}
	logger.Info("database ready", "path", cfg.DBPath(), "schema_version", schemaVersion, "boot_count", boots)
	// The server's time zone (#168), read at every start (a restore at
	// setup restarts here), before the background tasks and the HTTP server:
	// the lines above are in the machine's zone, the ones below in the
	// server's.
	if err := api.ApplyServerZone(ctx, database, logger); err != nil {
		return err
	}
	if err := pauseRestoredOffsite(ctx, database, cfg.DataDir, restored, logger); err != nil {
		return err
	}

	// A key that is missing, unusable or does not match the stored secrets
	// locks them and is logged, not fatal: the files must stay reachable.
	vault, err := secrets.Open(ctx, database, logger, cfg.SecretKeyPath())
	if err != nil {
		return err
	}

	// The storage chosen at setup (local until then). S3 keys that cannot be
	// read (store locked, store reset) do not stop Orrby: file requests answer
	// 503 storage_unavailable, and an admin repairs it in Administration >
	// Storage, which swaps the storage in without a restart. S3 is not
	// contacted here: a service that is down shows in the checkup.
	// Every storage is built by one factory, which shares the encryption of
	// the files with every S3 of the managed storage.
	crypt, err := loadCrypt(ctx, database, vault, logger)
	if err != nil {
		return err
	}
	factory := storage.NewFactory(crypt)
	chosen, status, err := factory.Select(ctx, store.New(database), vault, filepath.Join(cfg.DataDir, "files"))
	if err != nil {
		return err
	}
	if status.State == storage.StateReady {
		logger.Info("storage ready", "kind", status.Kind)
	} else {
		logger.Error("storage unavailable: file requests fail until an admin repairs it in Administration > Storage",
			"kind", status.Kind, "state", string(status.State))
	}
	blobs := storage.NewHolder(chosen, status)

	// The mounted spaces: opened, scanned when the last scan did not end,
	// watched and rescanned every hour, until the shutdown. They keep their
	// own scans and watchers, out of the scheduler. They stop after the HTTP
	// server and the background tasks (nothing uses them any more) and
	// before the database closes (a scan writes the index).
	mounts := space.NewManager(space.ManagerConfig{
		DB: database, MountsDir: cfg.MountsDir, DataDir: cfg.DataDir, Logger: logger,
	})
	// Not ctx: a signal must not stop them before the HTTP server has
	// finished its requests; the deferred stopMounts does, after it.
	mountsCtx, stopMounts := context.WithCancel(context.WithoutCancel(ctx))
	mountsDone := make(chan struct{})
	go func() {
		defer close(mountsDone)
		// Start blocks until mountsCtx ends, then waits for the scans.
		if err := mounts.Start(mountsCtx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("mounted spaces", "error", err.Error())
		}
	}()
	defer func() {
		stopMounts()
		<-mountsDone
	}()

	// The background work. The heavy-job slots are shared by the previews
	// and the addons (Host.HeavySlot). An addon whose tasks panic too often
	// is put in error by the registry; the core's own tasks are only logged
	// and keep running. The registry is set before any group exists.
	var addons *addonhost.Registry
	sched := scheduler.New(scheduler.Options{Logger: logger, OnTooManyPanics: func(owner string) {
		addons.TooManyPanics(owner)
	}})
	slots := scheduler.NewSlots(cfg.HeavyJobs)
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), cmp.Or(o.tasksWait, tasksWait))
		defer cancel()
		if err := sched.Stop(stopCtx); err != nil {
			logger.Error("background tasks still running at shutdown: closing the database anyway",
				"error", err.Error())
		}
	}()

	compiled := o.addons
	if compiled == nil {
		compiled = all.Addons()
	}
	// The task queue (#228): at most ORRBY_HEAVY_JOBS tasks at once, each in
	// a heavy-job slot shared with previews and hashes. Addons register
	// their kinds through their Host.
	taskQueue := newTaskQueue(cfg, database, logger, slots)
	addons = addonhost.New(addonhost.Options{
		DB: database, Logger: logger, Addons: compiled, Scheduler: sched, Slots: slots,
		Secrets: vault, Tasks: taskQueue, StartTimeout: o.startTimeout, BackupDir: backupDir,
		Version: o.Version, CoreCopy: coreCopy,
	})

	// The Tools service, or the local ffmpeg, and the internal listener it
	// reads files from. A listener that cannot start is logged, not fatal:
	// only the video previews wait.
	toolsClient, toolsLn := setupTools(ctx, cfg, logger)

	memTotal := memoryLimit(logger, cfg.HeavyJobs)
	// The check for a new version: once a day, on by default, a switch in
	// Administration > About (internal/update).
	updates := update.New(store.New(database), logger)
	// A restore at setup, once done, restarts Orrby (ErrRestart).
	restart := make(chan struct{}, 1)
	askRestart := func() {
		select {
		case restart <- struct{}{}:
		default:
		}
	}
	if o.onRestart != nil {
		o.onRestart(askRestart)
	}
	apiServer, err := api.NewServer(api.Options{
		StorageFactory: factory,
		Logger:         logger,
		PrintSetupCode: func(code string) { logSetupCode(logger, code, cfg.BaseURL) },
		DB:             database,
		BaseURL:        cfg.BaseURL,
		MountsDir:      cfg.MountsDir,
		TrustedProxies: cfg.TrustedProxies,
		Storage:        blobs,
		DataDir:        cfg.DataDir,
		Version:        o.Version,
		SchemaVersion:  schemaVersion,
		SecretKeyPath:  cfg.SecretKeyPath(),
		BackupDir:      cfg.BackupDir,
		UploadDir:      filepath.Join(cfg.DataDir, "uploads"),
		Secrets:        vault,
		Mounts:         mounts,
		MemoryTotal:    memTotal,
		HeavySlots:     slots,
		Addons:         addons,
		HashMaxMBps:    cfg.HashMaxMBps,
		Tools:          toolsClient,
		Tasks:          taskQueue,
		Updates:        updates,
		// The published image sets ORRBY_INSTALL=docker (Dockerfile); Podman
		// runs it too, and says so by `container=podman` and /run/.containerenv.
		Install: update.DetectInstallFrom(os.Getenv, fileExists),
		Restore: api.RestoreOptions{BackupDir: cfg.BackupDir, Done: askRestart},
	})
	if err != nil {
		if toolsLn != nil {
			_ = toolsLn.Close()
		}
		return err
	}
	// The computations a request leaves running for the next ones (GET
	// /home, the Storage page) end before the scheduler, the mounted spaces
	// and the database stop.
	defer apiServer.Close()
	if toolsLn != nil {
		stopTools := serveTools(toolsLn, apiServer.ToolsHandler(), logger)
		defer stopTools()
	}
	core := sched.Group(coreOwner)
	if err := startCoreTasks(core, apiServer, logger); err != nil {
		return err
	}
	if err := core.Go("update check", updates.Run); err != nil {
		return err
	}
	if toolsClient != nil {
		// Logs at boot whether jobs can run (Available logs a change).
		if err := core.Go("tools check", func(ctx context.Context) { apiServer.ToolsAvailable(ctx) }); err != nil {
			return err
		}
	}
	// The added addons start after the core's tasks: an addon that fails is
	// put in error and Orrby serves anyway. Their deferred stop runs once the
	// HTTP server has stopped, before the scheduler stops.
	if err := addons.Boot(ctx, apiServer); err != nil {
		logger.Error("addons not started: Orrby runs without them", "error", err.Error())
	}
	defer addons.Stop()
	// The local command (orrby install, uninstall and list, #119), once the
	// added addons run. A socket that cannot be created is logged, not
	// fatal: only the command waits. It stops at the shutdown, before the
	// addons.
	// Before it, the changes saved while Orrby was stopped, under the lock
	// a command takes to save one: held until the socket listens, so that a
	// command never saves a change once they were read.
	// Then the lock is kept shared until Run returns, with or without the
	// socket: a command that finds no socket then knows Orrby runs, and
	// saves nothing for a start that may come much later.
	ctlAdmin := controlAdmin{reg: addons, srv: apiServer, envBaseURL: cfg.BaseURL}
	bootLock, locked := control.LockPending(cfg.DataDir, logger)
	if locked {
		control.ApplyPending(ctx, control.PendingOptions{DataDir: cfg.DataDir, Admin: ctlAdmin, Logger: logger})
	}
	ctl, ctlErr := control.Start(control.Options{
		Path: control.SocketPath(cfg.DataDir), Admin: ctlAdmin,
		Logger: logger, Lang: control.LangFromEnv(),
	})
	defer bootLock.Running(logger)()
	if ctlErr != nil {
		logControlFailure(logger, cfg.DataDir, ctlErr)
	} else {
		logger.Info("control socket ready", "path", control.SocketPath(cfg.DataDir))
		defer ctl.Close()
	}
	if o.afterTasks != nil {
		o.afterTasks(sched, database)
	}

	handlers := &handlerTracker{}
	srv := &http.Server{
		Addr:    net.JoinHostPort("", strconv.Itoa(cfg.Port)),
		Handler: refuseOnAddr(toolsGuardIP(cfg, toolsLn), handlers.wrap(apiServer.Handler(web.Build()))),
		// A slow or stalled client cannot hold a connection forever. Upload
		// and download routes will set their own deadlines through
		// http.ResponseController (download and upload do).
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		// net/http's own lines (a handler that panicked, a bad TLS hello) go
		// through the server's logger, in the server's zone.
		ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}
	if o.listen != nil {
		if o.Listener, err = o.listen(); err != nil {
			return err
		}
	}
	serveErr := make(chan error, 1)
	go func() {
		addr := srv.Addr
		if o.Listener != nil {
			addr = o.Listener.Addr().String()
		}
		logger.Info("orrby listening", "version", o.Version, "addr", addr)
		apiServer.PrintSetupCode()
		if o.Listener != nil {
			serveErr <- srv.Serve(o.Listener)
			return
		}
		serveErr <- srv.ListenAndServe()
	}()

	restarting := false
	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	case <-restart:
		restarting = true
		logger.Info("restarting to open the restored server")
	}

	// Graceful shutdown: stop accepting connections, let running requests
	// finish, then the deferred stops above, in reverse order.
	logger.Info("shutting down")
	// No new command while the requests finish.
	if ctl != nil {
		ctl.Close()
	}
	// The background tasks are cancelled with the signal, as in 0.1, not
	// after the drain: an hourly pass or a new preview must not start while
	// the requests finish (up to shutdownGrace + handlersWait). The deferred
	// Stop below then only waits for them.
	sched.Cancel()
	stopServer(srv, handlers, logger, shutdownGrace, handlersWait)
	if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Warn("HTTP server", "error", err.Error())
	}
	logger.Info("stopped")
	if restarting {
		return ErrRestart
	}
	return nil
}

// prepareServerBackupDir creates the folder of the server backups
// (ORRBY_BACKUP_DIR, by default <data>/server-backups) 0700, as a backup
// does, so that orrby backup --out can write there before the first
// automatic backup. A folder that cannot be created does not stop Orrby:
// a warning, and a backup to it says its usual error.
func prepareServerBackupDir(dir, dataDir string, logger *slog.Logger) {
	if dir == "" && dataDir != "" {
		dir = filepath.Join(dataDir, "server-backups")
	}
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		logger.Warn("the folder of the server backups cannot be created; a backup to it will fail",
			"folder", dir, "error", err.Error())
	}
}

// clearPausePending removes the mark of the pause; tests replace it.
var clearPausePending = serverbackup.ClearPausePending

// pauseRestoredOffsite pauses the off-site copy of a restored server
// before it serves, so that no copy leaves under the old server's prefix
// (api.PauseOffsiteAfterRestore), and writes "restore done" in the audit
// log in the same transaction: at the start that put the restore in place,
// or at a later one while the mark Recover wrote is there (the start that
// put it in place stopped before the pause). The mark goes once the pause
// is committed, so the audit line is written once. The pause records the
// id the mark holds: a mark that cannot be removed is found again at the
// next starts with that id, which then pauses and notes nothing, and only
// tries to remove it.
func pauseRestoredOffsite(ctx context.Context, database *sql.DB, dataDir string, restored bool, logger *slog.Logger) error {
	id, pending, err := serverbackup.PausePendingID(dataDir)
	if err != nil {
		return err
	}
	if !restored && !pending {
		return nil
	}
	done := audit.Event{At: time.Now(), Action: audit.BackupRestore}
	applied, err := api.PauseOffsiteAfterRestore(ctx, database, logger, id, done)
	if err != nil {
		return fmt.Errorf("pause the off-site copy of the restored server: %w", err)
	}
	if applied {
		logger.Info("restored server opened: the backup restored at setup is in place")
	}
	if !pending {
		return nil
	}
	if err := clearPausePending(dataDir); err != nil {
		// The pause is recorded with the id of the mark: the next starts
		// see it and only try to remove the mark again.
		logger.Warn("remove the mark of the pause after a restore: it will be tried again at the next start",
			"file", filepath.Join(dataDir, serverbackup.PausePendingFile), "error", err.Error())
	}
	return nil
}

// memoryLimit reads the memory of the machine or its container, sets the
// soft limit of the Go runtime from it (unless GOMEMLIMIT says otherwise),
// and returns it (0: unknown).
func memoryLimit(logger *slog.Logger, heavyJobs int) int64 {
	total := sysmem.Total()
	if total > 0 && os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(sysmem.GoLimit(total))
	}
	logger.Info("memory", "total", total, "go_limit", debug.SetMemoryLimit(-1),
		"preview_memory", sysmem.PreviewMemory(total), "preview_max_pixels", sysmem.MaxPixels(total),
		"heavy_jobs", heavyJobs)
	return total
}

// fileExists tells whether a file or folder is there (a Podman container has
// /run/.containerenv; see update.DetectInstall).
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// loadCrypt reads the encryption of the files before the storage is built.
// Its state must be known: an S3 that missed state on would serve sealed
// bytes as if they were the file. A files key that cannot be read is
// logged, not fatal: the encrypted files answer 503 until an admin repairs
// it, and the others stay reachable.
func loadCrypt(ctx context.Context, database *sql.DB, vault storage.SecretsReader, logger *slog.Logger) (*storage.Crypt, error) {
	return loadCryptWith(ctx, database, vault, logger, (*storage.Crypt).Load)
}

// loadCryptWith is loadCrypt with the second read of files_crypt (load,
// storage.Crypt.Load in production) given: a test makes only that read
// fail. When it fails after the first read said a state other than the
// one Crypt holds (off), the boot stops: Orrby would otherwise serve the
// encrypted bytes as plain ones.
func loadCryptWith(ctx context.Context, database *sql.DB, vault storage.SecretsReader, logger *slog.Logger,
	load func(*storage.Crypt, context.Context, *store.Queries, storage.SecretsReader) error,
) (*storage.Crypt, error) {
	q := store.New(database)
	row, err := q.GetFilesCrypt(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the encryption of the files: %w", err)
	}
	c := storage.NewCrypt()
	if err := load(c, ctx, q, vault); err != nil {
		if string(c.State()) != row.State {
			return nil, err
		}
		logger.Error("the files key cannot be read: encrypted files answer 503 until it is repaired",
			"state", row.State, "err", err)
	}
	return c, nil
}
