package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/tasks"
)

// newTaskQueue makes the task queue: at most ORRBY_HEAVY_JOBS tasks at once,
// each in a heavy-job slot shared with previews and hashes.
func newTaskQueue(cfg config.Config, database *sql.DB, logger *slog.Logger, slots tasks.Slots) *tasks.Queue {
	return tasks.New(tasks.Options{DB: database, Logger: logger, Limit: cfg.HeavyJobs, Slots: slots})
}

// coreOwner owns the core's background tasks in the scheduler.
const coreOwner = "core"

// The schedule of 0.1.0, kept as it was.
const (
	// cleanupEvery: expired sessions, unfinished uploads and the trash are
	// cleaned at start, then every hour.
	cleanupEvery = time.Hour
	// uploadMaxAge: an unfinished upload that received nothing for a day
	// is deleted.
	uploadMaxAge = 24 * time.Hour
	// trashRetention is how long trashed files stay before they are deleted.
	trashRetention = 30 * 24 * time.Hour
	// The objects nothing names (a crash between a commit and a delete):
	// an hour after the start, then every day.
	orphanFirst = time.Hour
	orphanEvery = 24 * time.Hour
	// changesRetention: the change feed (node_changes, v0.2) keeps a week;
	// it is purged at start and every hour, with the other cleanups.
	changesRetention = 7 * 24 * time.Hour
)

// coreServer is what the core's tasks run (*api.Server).
type coreServer interface {
	CleanSessionsOnce(ctx context.Context)
	CleanUploadsOnce(ctx context.Context, maxAge time.Duration)
	PurgeTrash(ctx context.Context, olderThan time.Duration)
	PurgeNodeChanges(ctx context.Context, olderThan time.Duration)
	PurgeHistory(ctx context.Context)
	MarkStorageAtStart(ctx context.Context)
	SweepOrphans(ctx context.Context)
	ResetPreviewJobs(ctx context.Context)
	PreviewWorkers() int
	PreviewWorker(ctx context.Context)
}

// hashServer runs the content hash worker (v0.2). A coreServer that is one
// (*api.Server) gets it started with the other tasks.
type hashServer interface {
	ResetHashJobs(ctx context.Context)
	HashWorker(ctx context.Context)
}

// taskServer runs the task queue (v0.4, #228). A coreServer that is one
// (*api.Server) gets its worker and its purge started with the other tasks.
// backupServer is the coreServer that runs the automatic backup of the
// server (issue #23).
type backupServer interface {
	ServerBackupLoop(ctx context.Context)
}

// storageMoveServer is the coreServer that runs the move of the storage
// (1.10.0): it resumes the open move at the start, then waits for work.
type storageMoveServer interface {
	StorageMoveLoop(ctx context.Context)
}

// filesCryptServer is the coreServer that runs the encryption of the files
// (1.12.0): Boot resumes an open pass once the server is open, then the
// engine waits for work.
type filesCryptServer interface {
	FilesCryptLoop(ctx context.Context)
}

type taskServer interface {
	TaskWorker(ctx context.Context)
	PurgeTasks(ctx context.Context)
}

// startCoreTasks starts the core's background tasks in g.
func startCoreTasks(g *scheduler.Group, srv coreServer, logger *slog.Logger) error {
	// Started from inside a task: the group may be stopping meanwhile,
	// which is not an error.
	later := func(name string, err error) {
		if err != nil && !errors.Is(err, scheduler.ErrStopped) {
			logger.Error("start a background task", "task", name, "error", err.Error())
		}
	}
	var hashes error
	if hs, ok := srv.(hashServer); ok {
		// The content hashes: the jobs a previous run held are freed, then
		// one worker reads the files, in a heavy-job slot each.
		hashes = g.Go("hash jobs reset", func(ctx context.Context) {
			hs.ResetHashJobs(ctx)
			if ctx.Err() == nil {
				later("hash worker", g.Go("hash worker", hs.HashWorker))
			}
		})
	}
	var queue error
	if ts, ok := srv.(taskServer); ok {
		// The task queue: its worker puts back what a stop left running,
		// then runs the queue; the tasks finished a week ago go every hour.
		queue = errors.Join(
			g.Go("task worker", ts.TaskWorker),
			g.Every("task purge", 0, cleanupEvery, ts.PurgeTasks),
		)
	}
	var backups error
	if bs, ok := srv.(backupServer); ok {
		backups = g.Go("server backup", bs.ServerBackupLoop)
	}
	var moves error
	if ms, ok := srv.(storageMoveServer); ok {
		moves = g.Go("storage move", ms.StorageMoveLoop)
	}
	var crypts error
	if fs, ok := srv.(filesCryptServer); ok {
		crypts = g.Go("files encryption", fs.FilesCryptLoop)
	}
	return errors.Join(
		hashes,
		queue,
		backups,
		moves,
		crypts,
		g.Every("expired sessions", 0, cleanupEvery, srv.CleanSessionsOnce),
		g.Every("unfinished uploads", 0, cleanupEvery, func(ctx context.Context) {
			srv.CleanUploadsOnce(ctx, uploadMaxAge)
		}),
		g.Every("trash purge", 0, cleanupEvery, func(ctx context.Context) {
			srv.PurgeTrash(ctx, trashRetention)
		}),
		g.Every("change feed purge", 0, cleanupEvery, func(ctx context.Context) {
			srv.PurgeNodeChanges(ctx, changesRetention)
		}),
		// The version history (#201): what is past its retention or its
		// caps. A core task: it runs with the history addon removed too,
		// and does nothing once no history is left.
		g.Every("history purge", 0, cleanupEvery, srv.PurgeHistory),
		// The storage is marked first; the first sweep comes an hour after
		// that, as in 0.1.0.
		g.Go("orphan sweep marker", func(ctx context.Context) {
			srv.MarkStorageAtStart(ctx)
			if ctx.Err() == nil {
				later("orphan sweep", g.Every("orphan sweep", orphanFirst, orphanEvery, srv.SweepOrphans))
			}
		}),
		// The preview workers: file types read from the content, thumbnails.
		// The jobs a previous run held are freed first. Each worker is its
		// own task, so a panic restarts that worker only.
		g.Go("preview jobs reset", func(ctx context.Context) {
			srv.ResetPreviewJobs(ctx)
			if ctx.Err() != nil {
				return
			}
			for i := range srv.PreviewWorkers() {
				later("preview worker", g.Go(fmt.Sprintf("preview worker %d", i+1), srv.PreviewWorker))
			}
		}),
	)
}
