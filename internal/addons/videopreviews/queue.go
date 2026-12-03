package videopreviews

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"strings"
	"time"

	"golang.org/x/image/draw"

	"github.com/quelquun667/orrby/internal/addon"
)

const (
	// tickInterval is how often the feed is read and the queue run.
	tickInterval = 10 * time.Second
	// feedPage and scanPage bound one read of the feed and of a rescan.
	feedPage = 500
	scanPage = 200
	// batch bounds the jobs of one tick, so the feed is read between them.
	batch = 20
	// maxAttempts is how many tries that fail for the file itself (not for
	// the Tools service) give it up until its content changes.
	maxAttempts = 3
	// retryDelay is the wait after a failed try, doubled at each one.
	retryDelay = time.Minute
	// refusedDelay is the wait before a video is tried again after Orrby
	// refused it to a job (moved, trashed and restored, or changed while it
	// was read, or its source does not answer): the try is not counted as a
	// failure, as the file may be fine. It doubles at each refusal in a row,
	// up to maxRefusedDelay, and the video is given up when refusedGiveUp
	// has passed since the first one.
	refusedDelay    = 5 * time.Minute
	maxRefusedDelay = 6 * time.Hour
	refusedGiveUp   = 7 * 24 * time.Hour
	// minToolsDelay and maxToolsDelay bound the wait after the Tools
	// service was found unavailable: it doubles at each try.
	minToolsDelay = 30 * time.Second
	maxToolsDelay = 15 * time.Minute
	// posterAt is where the poster is taken, as a part of the duration.
	posterAt = 0.10
	// The sizes of the thumbnails (their longest side).
	smallSize = 256
	largeSize = 1024
	// lastErrorMax bounds the message kept with a failed job.
	lastErrorMax = 300
)

// errToolsDown ends a run of the queue: the Tools service is unavailable.
var errToolsDown = errors.New("video previews: the Tools service is unavailable")

// isVideo reports whether the addon makes posters of the node.
func isVideo(n addon.Node) bool {
	return !n.IsDir && strings.HasPrefix(n.MIME, "video/")
}

// version names the content of a file as the Host shows it: a new upload
// or a change on the disk changes its size or its modification time.
func version(n addon.Node) string {
	return fmt.Sprintf("%d|%d", n.Size, n.Modified.UnixNano())
}

// tick reads the feed, then runs the queue.
func (a *Addon) tick(ctx context.Context) {
	h, err := a.h()
	if err != nil {
		return
	}
	if err := a.follow(ctx, h); err != nil && ctx.Err() == nil && !errors.Is(err, addon.ErrStopped) {
		h.Logger().WarnContext(ctx, "video previews: read the changes", "error", err.Error())
	}
	if err := a.work(ctx, h); err != nil && ctx.Err() == nil && !errors.Is(err, addon.ErrStopped) {
		h.Logger().WarnContext(ctx, "video previews: run the queue", "error", err.Error())
	}
}

// ---- The feed ----

// follow queues the videos the feed says are new or changed. On the first
// start, or when the feed was purged past the cursor, it rescans every
// video first, then follows the feed from where the rescan began.
func (a *Addon) follow(ctx context.Context, h addon.Host) error {
	db := h.DB()
	var cursor int64
	var scan sql.NullString
	err := db.QueryRowContext(ctx, `SELECT cursor, scan_after FROM a_videopreviews_state WHERE id = 1`).Scan(&cursor, &scan)
	if errors.Is(err, sql.ErrNoRows) {
		if cursor, err = restart(ctx, h, true); err != nil {
			return err
		}
		scan = sql.NullString{Valid: true}
	} else if err != nil {
		return err
	}
	if scan.Valid {
		if err := rescan(ctx, h, scan.String); err != nil {
			return err
		}
	}
	for {
		changes, err := h.Changes(ctx, cursor, feedPage)
		if errors.Is(err, addon.ErrCursorExpired) {
			h.Logger().InfoContext(ctx, "video previews: the change feed was purged past the cursor: every video is looked at again")
			if _, err := restart(ctx, h, false); err != nil {
				return err
			}
			return rescan(ctx, h, "")
		}
		if err != nil || len(changes) == 0 {
			return err
		}
		if err := apply(ctx, h, changes); err != nil {
			return err
		}
		cursor = changes[len(changes)-1].Seq
		if len(changes) < feedPage {
			return nil
		}
	}
}

// restart sets the cursor to the newest change and marks a rescan from the
// start: what changes during the rescan is read from the feed afterwards.
func restart(ctx context.Context, h addon.Host, first bool) (int64, error) {
	last, err := h.LastChange(ctx)
	if err != nil {
		return 0, err
	}
	q := `UPDATE a_videopreviews_state SET cursor = ?, scan_after = '' WHERE id = 1`
	if first {
		q = `INSERT INTO a_videopreviews_state (id, cursor, scan_after) VALUES (1, ?, '')`
	}
	_, err = h.DB().ExecContext(ctx, q, last)
	return last, err
}

// rescan queues, page by page from after, every live video whose posters
// were not made for its current content. Its position is saved with each
// page, so a stop resumes it.
func rescan(ctx context.Context, h addon.Host, after string) error {
	for {
		files, err := h.Nodes().Files(ctx, "video/", after, scanPage)
		if err != nil {
			return err
		}
		err = inTx(ctx, h.DB(), func(tx *sql.Tx) error {
			for _, n := range files {
				if err := want(ctx, tx, h.Now(), n, false); err != nil {
					return err
				}
				after = n.ID
			}
			var pos any = after
			if len(files) < scanPage {
				pos = nil
			}
			_, err := tx.ExecContext(ctx, `UPDATE a_videopreviews_state SET scan_after = ? WHERE id = 1`, pos)
			return err
		})
		if err != nil || len(files) < scanPage {
			return err
		}
	}
}

// apply queues or forgets the videos of one page of the feed, and moves
// the cursor past it, in one transaction.
func apply(ctx context.Context, h addon.Host, changes []addon.Change) error {
	return inTx(ctx, h.DB(), func(tx *sql.Tx) error {
		for _, c := range changes {
			switch c.Kind {
			// A move brings no new content: a job that a move made fail is
			// tried again by refused, which needs no change in the feed.
			case addon.ChangeCreated, addon.ChangeContent, addon.ChangeRestored:
				n, err := h.Nodes().Stat(ctx, c.NodeID)
				if errors.Is(err, addon.ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				if !isVideo(n) && c.Kind == addon.ChangeContent {
					// Its content is no longer a video (its posters went with
					// the change): its duration and its job go too, so that
					// Impact and GET media/{id} no longer count it.
					if err := forget(ctx, tx, c.NodeID); err != nil {
						return err
					}
					continue
				}
				if !isVideo(n) || n.Trashed {
					continue
				}
				if err := want(ctx, tx, h.Now(), n, c.Kind == addon.ChangeContent); err != nil {
					return err
				}
			case addon.ChangeDeleted:
				if err := forget(ctx, tx, c.NodeID); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE a_videopreviews_state SET cursor = ? WHERE id = 1`, changes[len(changes)-1].Seq)
		return err
	})
}

// want queues the video n unless its posters were made of its current
// content. A file queued already for that content keeps its job (and a
// failed one stays failed); changed says its content changed for sure (the
// core dropped its posters), whatever its size and time.
func want(ctx context.Context, tx *sql.Tx, now time.Time, n addon.Node, changed bool) error {
	v := version(n)
	if changed {
		if _, err := tx.ExecContext(ctx, `DELETE FROM a_videopreviews_media WHERE node_id = ?`, n.ID); err != nil {
			return err
		}
	} else {
		var made int
		err := tx.QueryRowContext(ctx, `SELECT count(*) FROM a_videopreviews_media WHERE node_id = ? AND version = ?`, n.ID, v).Scan(&made)
		if err != nil || made > 0 {
			return err
		}
	}
	reset := `excluded.version <> a_videopreviews_jobs.version`
	if changed {
		reset = `1`
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO a_videopreviews_jobs (node_id, version, not_before) VALUES (?, ?, ?)
		ON CONFLICT (node_id) DO UPDATE SET version = excluded.version, attempts = 0, failed = 0,
			not_before = excluded.not_before, last_error = '', refusals = 0, refused_since = 0 WHERE `+reset, n.ID, v, now.Unix())
	return err
}

// forget drops what the addon holds of a node deleted for good, or whose
// content is no longer a video (its thumbnails went with it).
func forget(ctx context.Context, tx *sql.Tx, nodeID string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM a_videopreviews_jobs WHERE node_id = ?`, nodeID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM a_videopreviews_media WHERE node_id = ?`, nodeID)
	return err
}

func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// ---- The queue ----

type job struct {
	nodeID       string
	attempts     int
	refusals     int
	refusedSince int64
}

// nextDue returns the job to run now, oldest due first.
func nextDue(ctx context.Context, db *sql.DB, now time.Time) (job, bool, error) {
	var j job
	err := db.QueryRowContext(ctx, `SELECT node_id, attempts, refusals, refused_since FROM a_videopreviews_jobs
		WHERE failed = 0 AND not_before <= ? ORDER BY not_before, node_id LIMIT 1`, now.Unix()).Scan(&j.nodeID, &j.attempts, &j.refusals, &j.refusedSince)
	if errors.Is(err, sql.ErrNoRows) {
		return job{}, false, nil
	}
	return j, err == nil, err
}

// work runs up to batch due jobs, each in a heavy-job slot. While the Tools
// service is unavailable it waits, with a delay that doubles from
// minToolsDelay to maxToolsDelay, and no job is counted as failed.
func (a *Addon) work(ctx context.Context, h addon.Host) error {
	a.mu.Lock()
	wait := h.Now().Before(a.toolsRetry)
	a.mu.Unlock()
	if wait {
		return nil
	}
	db := h.DB()
	if _, due, err := nextDue(ctx, db, h.Now()); err != nil || !due {
		return err
	}
	if !h.Tools().Available(ctx) {
		if ctx.Err() == nil {
			a.toolsDown(ctx, h)
		}
		return nil
	}
	for range batch {
		j, due, err := nextDue(ctx, db, h.Now())
		if err != nil || !due {
			return err
		}
		release, err := h.HeavySlot(ctx)
		if err != nil {
			return err
		}
		err = a.run(ctx, h, j)
		release()
		if errors.Is(err, errToolsDown) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// toolsDown delays the queue: the Tools service did not answer.
func (a *Addon) toolsDown(ctx context.Context, h addon.Host) {
	a.mu.Lock()
	first := a.toolsDelay == 0
	a.toolsDelay = min(max(2*a.toolsDelay, minToolsDelay), maxToolsDelay)
	a.toolsRetry = h.Now().Add(a.toolsDelay)
	delay := a.toolsDelay
	a.mu.Unlock()
	if first {
		h.Logger().InfoContext(ctx, "video previews: waiting for the Tools service (docker compose --profile outils up -d)",
			"retry_in", delay.String())
	}
}

// toolsUp ends the wait: a job ran through the Tools service.
func (a *Addon) toolsUp(ctx context.Context, h addon.Host) {
	a.mu.Lock()
	was := a.toolsDelay != 0
	a.toolsDelay, a.toolsRetry = 0, time.Time{}
	a.mu.Unlock()
	if was {
		h.Logger().InfoContext(ctx, "video previews: the Tools service answers again")
	}
}

// run makes the posters of one queued video and records its duration.
func (a *Addon) run(ctx context.Context, h addon.Host, j job) error {
	n, err := h.Nodes().Stat(ctx, j.nodeID)
	if errors.Is(err, addon.ErrNotFound) || (err == nil && (!isVideo(n) || n.Trashed)) {
		// Gone, trashed (a restore queues it again) or no longer a video.
		_, err := h.DB().ExecContext(ctx, `DELETE FROM a_videopreviews_jobs WHERE node_id = ?`, j.nodeID)
		return err
	}
	if err != nil {
		return err
	}
	v := version(n)
	m, thumbs, err := makePosters(ctx, h, n.ID)
	if err == nil {
		// The file must still be the one that was read. If its content
		// changed, the feed brings it again (ChangeContent): the job goes.
		var now addon.Node
		if now, err = h.Nodes().Stat(ctx, n.ID); err == nil && version(now) != v {
			_, err := h.DB().ExecContext(ctx, `DELETE FROM a_videopreviews_jobs WHERE node_id = ?`, j.nodeID)
			return err
		}
	}
	if err == nil {
		err = h.PutThumbnails(ctx, n.ID, thumbs)
	}
	if err != nil {
		return a.failed(ctx, h, j, err)
	}
	a.toolsUp(ctx, h)
	var duration any
	if m.Duration > 0 {
		duration = m.Duration
	}
	return inTx(ctx, h.DB(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM a_videopreviews_jobs WHERE node_id = ?`, n.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO a_videopreviews_media
			(node_id, version, duration, width, height, posters, made_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			n.ID, v, duration, m.Width, m.Height, len(thumbs), h.Now().Unix())
		return err
	})
}

// makePosters probes the video, takes its poster at a tenth of its duration and
// returns its thumbnails.
func makePosters(ctx context.Context, h addon.Host, nodeID string) (addon.Media, []addon.Thumbnail, error) {
	t := h.Tools()
	m, err := t.Probe(ctx, nodeID)
	if err != nil {
		return m, nil, err
	}
	img, read, err := t.Poster(ctx, nodeID, m.Duration*posterAt, posterWidth(m))
	if err != nil {
		return m, nil, err
	}
	if read != m.Version {
		// Changed or moved between the probe and the poster: the duration
		// may not be the poster's.
		return m, nil, fmt.Errorf("node %s changed between its probe and its poster: %w", nodeID, addon.ErrNotFound)
	}
	thumbs, err := thumbnails(img)
	for i := range thumbs {
		// PutThumbnails keeps them only while the file is the one ffmpeg read.
		thumbs[i].Version = read
	}
	return m, thumbs, err
}

// failed records a try that did not end with posters.
func (a *Addon) failed(ctx context.Context, h addon.Host, j job, cause error) error {
	db := h.DB()
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(cause, addon.ErrStopped):
		return cause
	case errors.Is(cause, addon.ErrToolsUnavailable):
		a.toolsDown(ctx, h)
		return errToolsDown
	}
	if errors.Is(cause, addon.ErrHasThumbnails) {
		// Orrby made thumbnails of it itself: nothing to do, and nothing
		// failed. A change of its content queues it again.
		_, err := db.ExecContext(ctx, `DELETE FROM a_videopreviews_jobs WHERE node_id = ?`, j.nodeID)
		return err
	}
	msg := cause.Error()
	if len(msg) > lastErrorMax {
		msg = msg[:lastErrorMax]
	}
	if errors.Is(cause, addon.ErrNotFound) {
		return refused(ctx, h, j, msg)
	}
	attempts := j.attempts + 1
	if errors.Is(cause, addon.ErrUnreadable) || attempts >= maxAttempts {
		h.Logger().InfoContext(ctx, "video previews: no poster for this file", "node", j.nodeID, "reason", msg)
		_, err := db.ExecContext(ctx, `UPDATE a_videopreviews_jobs SET attempts = ?, failed = 1, last_error = ? WHERE node_id = ?`,
			attempts, msg, j.nodeID)
		return err
	}
	next := h.Now().Add(retryDelay << (attempts - 1))
	_, err := db.ExecContext(ctx, `UPDATE a_videopreviews_jobs SET attempts = ?, not_before = ?, last_error = ? WHERE node_id = ?`,
		attempts, next.Unix(), msg, j.nodeID)
	return err
}

// refused handles a job that found its file gone, moved, trashed or
// changed meanwhile (Orrby refused the file to the job, or the thumbnails
// were refused). A move, or a trash and a restore, brings no new content,
// so the feed would not queue it again: a video still there waits
// refusedDelay and is tried again, the try not counted. Anything else drops
// the job: a restore or a change in the feed queues the file again.
func refused(ctx context.Context, h addon.Host, j job, msg string) error {
	db := h.DB()
	n, err := h.Nodes().Stat(ctx, j.nodeID)
	switch {
	case err == nil && isVideo(n) && !n.Trashed:
		now := h.Now()
		since := j.refusedSince
		if since == 0 {
			since = now.Unix()
		}
		if now.Sub(time.Unix(since, 0)) >= refusedGiveUp {
			reason := "given up: refused for " + refusedGiveUp.String() + " (" + msg + ")"
			h.Logger().InfoContext(ctx, "video previews: no poster for this file", "node", j.nodeID, "reason", reason)
			_, err = db.ExecContext(ctx, `UPDATE a_videopreviews_jobs SET failed = 1, refusals = ?, refused_since = ?, last_error = ? WHERE node_id = ?`,
				j.refusals+1, since, reason[:min(len(reason), lastErrorMax)], j.nodeID)
			return err
		}
		next := now.Add(refusedBackoff(j.refusals))
		_, err = db.ExecContext(ctx, `UPDATE a_videopreviews_jobs SET not_before = ?, refusals = ?, refused_since = ?, last_error = ? WHERE node_id = ?`,
			next.Unix(), j.refusals+1, since, msg, j.nodeID)
		return err
	case err != nil && !errors.Is(err, addon.ErrNotFound):
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM a_videopreviews_jobs WHERE node_id = ?`, j.nodeID)
	return err
}

// refusedBackoff is the wait after the refusals-th refusal in a row (the
// first is 0): refusedDelay, doubled each time, at most maxRefusedDelay.
func refusedBackoff(refusals int) time.Duration {
	if refusals >= 8 {
		return maxRefusedDelay
	}
	return min(refusedDelay<<refusals, maxRefusedDelay)
}

// ---- Posters ----

// posterWidth is the width to ask for so that the longest side of the
// poster is at most largeSize (the Tools service never enlarges).
func posterWidth(m addon.Media) int {
	if m.Width > 0 && m.Height > m.Width {
		return max(1, largeSize*m.Width/m.Height)
	}
	return largeSize
}

// maxPosterSide and maxPosterPixels bound the poster the Tools service
// sends back, checked from its header before it is decoded: a few kilobytes of
// JPEG can declare a picture that takes gigabytes to decode. The request is
// for at most largeSize, so twice that is generous.
const (
	maxPosterSide   = 2 * largeSize
	maxPosterPixels = maxPosterSide * maxPosterSide
)

// thumbnails turns a JPEG poster into the 256 thumbnail, and the 1024 one
// when the poster is larger than 256 (a small video has only the first).
// Every thumbnail is encoded again here: the bytes of the Tools service are
// never kept or served as they came.
func thumbnails(img []byte) ([]addon.Thumbnail, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(img))
	if err != nil {
		return nil, fmt.Errorf("read the poster: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, errors.New("the poster is empty")
	}
	if cfg.Width > maxPosterSide || cfg.Height > maxPosterSide || cfg.Width*cfg.Height > maxPosterPixels {
		return nil, fmt.Errorf("the poster is too large (%dx%d pixels)", cfg.Width, cfg.Height)
	}
	src, err := jpeg.Decode(bytes.NewReader(img))
	if err != nil {
		return nil, fmt.Errorf("read the poster: %w", err)
	}
	b := src.Bounds()
	longest := max(b.Dx(), b.Dy())
	if longest == 0 {
		return nil, errors.New("the poster is empty")
	}
	small, err := scale(src, min(longest, smallSize))
	if err != nil {
		return nil, err
	}
	out := []addon.Thumbnail{{Size: smallSize, MIME: "image/jpeg", Data: small}}
	if longest > smallSize {
		large, err := scale(src, min(longest, largeSize))
		if err != nil {
			return nil, err
		}
		out = append(out, addon.Thumbnail{Size: largeSize, MIME: "image/jpeg", Data: large})
	}
	return out, nil
}

// scale returns src as a JPEG whose longest side is longest pixels.
func scale(src image.Image, longest int) ([]byte, error) {
	b := src.Bounds()
	w, h := longest, max(1, longest*b.Dy()/b.Dx())
	if b.Dy() > b.Dx() {
		w, h = max(1, longest*b.Dx()/b.Dy()), longest
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// mediaState is what GET media/{id} answers of a video.
func mediaState(ctx context.Context, db *sql.DB, nodeID string) (mediaJSON, error) {
	out := mediaJSON{State: stateNone}
	var duration sql.NullFloat64
	var posters int
	err := db.QueryRowContext(ctx, `SELECT duration, posters FROM a_videopreviews_media WHERE node_id = ?`, nodeID).Scan(&duration, &posters)
	switch {
	case err == nil:
		out.State = stateReady
		if duration.Valid {
			out.DurationSeconds = &duration.Float64
		}
		return out, nil
	case !errors.Is(err, sql.ErrNoRows):
		return out, err
	}
	var failed int
	err = db.QueryRowContext(ctx, `SELECT failed FROM a_videopreviews_jobs WHERE node_id = ?`, nodeID).Scan(&failed)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return out, nil
	case err != nil:
		return out, err
	case failed == 1:
		out.State = stateFailed
	default:
		out.State = statePending
	}
	return out, nil
}
