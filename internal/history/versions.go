package history

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/httpfile"
	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/storage"
)

// Versions lists the versions of a file (addon.History.Versions).
func (r *Reader) Versions(ctx context.Context, viewer addon.UserID, nodeID string) (addon.VersionList, error) {
	if !validNodeID(nodeID) {
		return addon.VersionList{}, addon.ErrInvalidRequest
	}
	var out addon.VersionList
	err := r.readTx(ctx, func(q *store.Queries) error {
		p, err := person(ctx, q, viewer)
		if err != nil {
			return err
		}
		nn, err := resolveNode(ctx, q, p, nodeID)
		if err != nil {
			return err
		}
		if nn.node.IsDir || !access.Allows(nn.level, access.View) {
			return addon.ErrNotFound
		}
		hs, err := historySpace(ctx, q, nn.sc.sp)
		if err != nil {
			return err
		}
		lines, err := q.HistoryNodeLines(ctx, nodeID)
		if err != nil {
			return fmt.Errorf("history: lines of %s: %w", nodeID, err)
		}
		authors, err := q.HistoryVersionAuthors(ctx, store.HistoryVersionAuthorsParams{SpaceID: nn.node.SpaceID, NodeID: nodeID})
		if err != nil {
			return fmt.Errorf("history: authors of %s: %w", nodeID, err)
		}
		by := map[string][]store.HistoryVersionAuthorsRow{}
		for _, a := range authors {
			by[a.ObjectKey.String] = append(by[a.ObjectKey.String], a)
		}
		out = addon.VersionList{Floor: unix(hs.FloorAt), Versions: r.versionsOf(nn.node, lines, by)}
		return nil
	})
	if err != nil {
		return addon.VersionList{}, err
	}
	return out, nil
}

// versionsOf turns the lines of a file into its versions, newest first: a
// version starts at a line whose content differs from the line before, and
// lasts until the next one (or the file's deletion for good, before it came
// back with the same id).
func (r *Reader) versionsOf(n store.Node, lines []store.HistoryNodeLinesRow, by map[string][]store.HistoryVersionAuthorsRow) []addon.FileVersion {
	vs := []addon.FileVersion{}
	var keys []sql.NullString // the object of each version
	open := false
	var prev sql.NullString
	for _, l := range lines {
		if l.Kind == "gone" || l.IsDir || !l.ObjectKey.Valid {
			if open {
				vs[len(vs)-1].Until = unix(l.At)
			}
			open, prev = false, sql.NullString{}
			continue
		}
		if open && l.ObjectKey == prev {
			if l.Sha256.Valid {
				vs[len(vs)-1].SHA256 = l.Sha256.String
			}
			continue
		}
		if open {
			vs[len(vs)-1].Until = unix(l.At)
		}
		v := addon.FileVersion{ID: r.sealVersion(n.ID, l.ID), At: unix(versionDate(l)), Size: l.Size, SHA256: l.Sha256.String,
			Available: l.Kept != 0}
		if a, ok := authorOf(by[l.ObjectKey.String], v.At.Unix()); ok {
			v.By, v.ByName = addon.UserID(a.UserID), a.Username
		}
		vs = append(vs, v)
		keys = append(keys, l.ObjectKey)
		open, prev = true, l.ObjectKey
	}
	if last := len(vs) - 1; last >= 0 && open && keys[last] == n.ObjectKey {
		vs[last].Current = true
	}
	slices.Reverse(vs)
	return vs
}

// versionDate is the date of a version that starts at line l: the line's
// date when it brought the content (create, content); otherwise the
// content came before the first line kept (the baseline, or the purge
// compacted the lines under the floor) and modified_at, the content's date
// (a rename or a move leaves it), dates it. The version's id names that
// first line: a compaction that drops it makes the id answer ErrNotFound,
// never another content.
func versionDate(l store.HistoryNodeLinesRow) int64 {
	if l.Kind == "create" || l.Kind == "content" {
		return l.At
	}
	return min(l.ModifiedAt, l.At)
}

// authorOf is who wrote the content of a version dated at, among the
// events naming its object (oldest first): the last one at or before that
// date, as a content brought back names an old object again; else the
// first one after it (the event dated a second after the line).
func authorOf(events []store.HistoryVersionAuthorsRow, at int64) (store.HistoryVersionAuthorsRow, bool) {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].At <= at {
			return events[i], true
		}
	}
	if len(events) > 0 {
		return events[0], true
	}
	return store.HistoryVersionAuthorsRow{}, false
}

// ServeVersion writes the content of one version of a file
// (addon.History.ServeVersion).
func (r *Reader) ServeVersion(w http.ResponseWriter, r0 *http.Request, viewer addon.UserID, nodeID, versionID string, download bool) error {
	as := ""
	if !download {
		as = r0.URL.Query().Get("as")
	}
	if !validNodeID(nodeID) || versionID == "" || (as != "" && as != "svg") {
		return addon.ErrInvalidRequest
	}
	ctx := r0.Context()
	var line store.HistoryLineRow
	err := r.readTx(ctx, func(q *store.Queries) error {
		p, err := person(ctx, q, viewer)
		if err != nil {
			return err
		}
		nn, err := resolveNode(ctx, q, p, nodeID)
		if err != nil {
			return err
		}
		if nn.node.IsDir {
			return addon.ErrNotFound
		}
		id, err := r.OpenVersion(nodeID, versionID)
		if err != nil {
			return err
		}
		line, err = q.HistoryLine(ctx, store.HistoryLineParams{ID: id, NodeID: nodeID})
		if errors.Is(err, sql.ErrNoRows) {
			return addon.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("history: line %d: %w", id, err)
		}
		return checkServe(nn, download, line, func() error {
			_, err := historySpace(ctx, q, nn.sc.sp)
			return err
		})
	})
	if err != nil {
		return err
	}

	obj, err := r.storage.Open(ctx, line.ObjectKey.String)
	if errors.Is(err, storage.ErrNotFound) {
		r.logger.ErrorContext(ctx, "old version missing", "node", nodeID, "key", line.ObjectKey.String)
		return addon.ErrVersionGone
	}
	if err != nil {
		return fmt.Errorf("history: open version of %s: %w", nodeID, err)
	}
	defer func() { _ = obj.Close() }()

	h := httpfile.Download(line.Name)
	if !download {
		ctype, inline := preview.View(line.Mime)
		kind := "attachment"
		if inline {
			kind = "inline"
		}
		h = httpfile.Headers{ContentType: ctype, Disposition: httpfile.Disposition(kind, line.Name), CSP: httpfile.ContentCSP}
		if as == "svg" {
			// Only when the content is an SVG, read now: an SVG as a
			// picture, sandboxed like the rest.
			head, err := preview.ReadHead(obj)
			if err == nil && preview.Detect(line.Name, head) != preview.SVG {
				return addon.ErrInvalidRequest
			}
			if err == nil {
				_, err = obj.Seek(0, io.SeekStart)
			}
			if err != nil {
				return fmt.Errorf("history: read version of %s: %w", nodeID, err)
			}
			h.ContentType, h.Disposition = preview.SVG, httpfile.Disposition("inline", line.Name)
		}
	}
	httpfile.Serve(w, r0, obj, line.Size, unix(line.At), h, r.logger)
	return nil
}

// checkServe applies the rest of the contract's order to a version found
// on a node the viewer may see: without "view", ErrNotFound for the
// content (as checkPreview); then ErrHistoryUnavailable (unavailable);
// then ErrForbidden for a download without "view" (as checkDownload);
// then ErrVersionGone when the content is no longer kept.
func checkServe(nn nodeNow, download bool, line store.HistoryLineRow, unavailable func() error) error {
	view := access.Allows(nn.level, access.View)
	if !download && !view {
		return addon.ErrNotFound
	}
	if err := unavailable(); err != nil {
		return err
	}
	if !view {
		return addon.ErrForbidden
	}
	if line.IsDir || !line.ObjectKey.Valid || line.Kind == "gone" || line.Kept == 0 {
		return addon.ErrVersionGone
	}
	return nil
}
