package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/files"
	"github.com/quelquun667/orrby/internal/setup"
	"github.com/quelquun667/orrby/internal/space"
)

// Mounted spaces in Administration > Storage (phase 3bis contract). Types
// mirror web/src/lib/api/types.ts (AdminMount, AddMountRequest...); the
// handlers are stubs answering 501 until builder B fills them.
//
// Every change here is sent by the page's "Save" (PLAN §8.4), one request per
// pending change, in the order: removals, changes, additions.

var (
	// errSpaceOffline: a file read or write in a mounted space whose folder
	// is missing or unmounted (space.ErrOffline). Listings still answer
	// from the index, with space.scan.state offline.
	errSpaceOffline = &apiError{status: http.StatusServiceUnavailable, code: "space_offline",
		message: "This folder is not available on the server right now."}
	// errMountReadOnlyFS: the space is writable in Orrby but its file system
	// refused the write (space.ErrReadOnlyFS).
	errMountReadOnlyFS = &apiError{status: http.StatusConflict, code: "mount_read_only_fs",
		message: "The server's disk refused the change: this folder is read-only there."}
	// errMountTrashTaken: the root of a mounted space holds a .trash Orrby
	// did not make (space.ErrTrashTaken: another spelling, a link, or one
	// without the space's mark), so nothing can be put in its trash.
	errMountTrashTaken = &apiError{status: http.StatusConflict, code: "mount_trash_taken",
		message: "The trash of this folder is blocked on the server's disk: a folder named like .trash, which Orrby did not make, is in its place. Tell the administrator."}
	// errMountUnsafeFS: the file system of the space can neither rename
	// without replacing (RENAME_NOREPLACE) nor make a hard link
	// (space.ErrNoSafeRename): Orrby refuses to write rather than risk
	// overwriting a file another program made meanwhile.
	errMountUnsafeFS = &apiError{status: http.StatusConflict, code: "mount_unsafe_fs",
		message: "This file system does not allow a write without the risk of overwriting a file."}
	// errMountConfirm: DELETE /admin/storage/mounts/{id} without the space's
	// exact name in confirm.
	errMountNotFound = &apiError{status: http.StatusNotFound, code: "not_found",
		message: "This file or folder does not exist."}
	errMountConfirm = &apiError{status: http.StatusConflict, code: "mount_confirm",
		message: "Type the name of the space to remove it."}
	// errFileChanged: another program wrote to the file while Orrby read it
	// (space.ErrChanged); the client asks again.
	errFileChanged = &apiError{status: http.StatusConflict, code: "file_changed",
		message: "This file changed on the server while it was being read. Try again."}
	// errMountSuspectEmpty: the folder is empty on the disk while files were
	// indexed (space.ErrSuspectEmpty); nothing is removed until an admin
	// confirms with a rescan.
	errMountSuspectEmpty = &apiError{status: http.StatusConflict, code: "mount_suspect_empty",
		message: "This folder looks empty on the server while files were indexed. An administrator must confirm it in Administration > Storage."}
)

// mountScanJSON is MountScan: where a mounted space's index stands.
type mountScanJSON struct {
	State      space.State      `json:"state"`
	Files      int64            `json:"files"`
	Dirs       int64            `json:"dirs"`
	Bytes      int64            `json:"bytes"`
	Skipped    map[string]int64 `json:"skipped"`
	StartedAt  *time.Time       `json:"startedAt"`  // null before the first scan
	FinishedAt *time.Time       `json:"finishedAt"` // null while running
	Watch      space.WatchState `json:"watch"`
	// Error: with state error, denied, io, root or other; with
	// suspect_empty, replaced (the folder there is another one) or "" (the
	// folder was emptied).
	Error   string           `json:"error,omitempty"`
	Problem space.RootReason `json:"problem,omitempty"`
	// Offline lists the subfolders kept as indexed because the disk
	// mounted on them is not (live status only).
	Offline []string `json:"offline,omitempty"`
}

// spaceScanJSON is SpaceScan, the light form in GET /spaces and listings.
type spaceScanJSON struct {
	State space.State `json:"state"`
	Files int64       `json:"files"`
}

// mountAccessJSON is MountAccess: one user's level at the space root
// (acl_entries with node_id NULL). Admins have full access anyway.
type mountAccessJSON struct {
	UserID int64  `json:"userId"`
	Level  string `json:"level"` // "read" or "write"
}

// adminMountJSON is AdminMount.
type adminMountJSON struct {
	ID         int64             `json:"id"`
	Name       string            `json:"name"`
	Path       string            `json:"path"`
	ReadOnly   bool              `json:"readOnly"`
	ShowHidden bool              `json:"showHidden"`
	Access     []mountAccessJSON `json:"access"`
	Scan       mountScanJSON     `json:"scan"`
}

// availableMountJSON is Mount: a folder under ORRBY_MOUNTS_DIR, with the
// reason it cannot be mounted (problem) and whether its file system is
// mounted read-only.
type availableMountJSON struct {
	Path       string           `json:"path"`
	Name       string           `json:"name"`
	Problem    space.RootReason `json:"problem,omitempty"`
	ReadOnlyFS bool             `json:"readOnlyFs"`
	// Mounted is the id of the space already using it, 0 if none.
	Mounted int64 `json:"mountedSpaceId,omitempty"`
}

// addMountRequest is POST /admin/storage/mounts. 422 fields: path (required,
// invalid, taken, nested, denied, or a space.RootReason: missing, not_dir,
// not_under_mounts, is_data, contains_data, inside_data, unverified), name (required, too_long, taken),
// access.<i>.userId (invalid), access.<i>.level (invalid).
type addMountRequest struct {
	Path       string            `json:"path"`
	Name       string            `json:"name"` // "" = the folder's name
	ReadOnly   bool              `json:"readOnly"`
	ShowHidden bool              `json:"showHidden"`
	Access     []mountAccessJSON `json:"access"`
}

// updateMountRequest is PATCH /admin/storage/mounts/{id}; absent fields keep
// their value; access replaces the whole list.
type updateMountRequest struct {
	Name       *string            `json:"name"`
	ReadOnly   *bool              `json:"readOnly"`
	ShowHidden *bool              `json:"showHidden"`
	Access     *[]mountAccessJSON `json:"access"`
}

// removeMountRequest is DELETE /admin/storage/mounts/{id}: confirm is the
// space's name, typed by the admin. The index goes; the folder and its
// .trash stay on the disk.
type removeMountRequest struct {
	Confirm string `json:"confirm"`
}

// rescanRequest is POST /admin/storage/mounts/{id}/rescan. confirmEmpty
// accepts that a suspect_empty space is really empty.
type rescanRequest struct {
	ConfirmEmpty bool `json:"confirmEmpty"`
}

// mountResponse answers the add, update and rescan routes.
type mountResponse struct {
	Mount adminMountJSON `json:"mount"`
}

// mountRoutes registers the mounted spaces routes under /admin (admins).
func (s *Server) mountRoutes(r chi.Router) {
	r.Post("/storage/mounts", s.addMount)
	r.Patch("/storage/mounts/{id}", s.updateMount)
	r.Delete("/storage/mounts/{id}", s.removeMount)
	r.Post("/storage/mounts/{id}/rescan", s.rescanMount)
}

// mountNameMax is the longest name of a mounted space, in bytes.
const mountNameMax = 255

// addMount: ResolveRoot, then in one transaction the spaces row (type
// mounted), the mounts row and the root access entries; then Mounts.Add
// starts the first scan. 201 mountResponse.
func (s *Server) addMount(w http.ResponseWriter, r *http.Request) {
	var req addMountRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	if req.Name == "" && req.Path != "" {
		req.Name = filepath.Base(req.Path)
	}
	var out adminMountJSON
	err := s.withTx(ctx, func(q *store.Queries) error {
		fields := map[string]string{}
		resolved, code, err := s.checkMountPath(ctx, q, req.Path)
		if err != nil {
			return err
		} else if code != "" {
			fields["path"] = code
		}
		if code, err := checkMountName(ctx, q, req.Name, 0); err != nil {
			return err
		} else if code != "" {
			fields["name"] = code
		}
		if err := checkMountAccess(ctx, q, req.Access, fields); err != nil {
			return err
		}
		if len(fields) > 0 {
			return &apiError{status: http.StatusUnprocessableEntity, code: "validation",
				message: "Some fields are invalid.", fields: fields}
		}
		sp, err := q.CreateSpace(ctx, store.CreateSpaceParams{Name: req.Name, Type: "mounted",
			RootPath: sql.NullString{String: resolved, Valid: true}, ReadOnly: req.ReadOnly})
		if err != nil {
			return fmt.Errorf("create the mounted space: %w", err)
		}
		if err := q.CreateMount(ctx, store.CreateMountParams{SpaceID: sp.ID, ShowHidden: req.ShowHidden}); err != nil {
			return fmt.Errorf("create the mounts row: %w", err)
		}
		if err := setMountAccess(ctx, q, sp.ID, req.Access); err != nil {
			return err
		}
		if err := s.auditMountSaved(ctx, q, r, audit.MountAdd, spaceAudit{root: map[aclKey]string{}}, sp.ID); err != nil { // #277
			return err
		}
		out, err = s.adminMount(ctx, q, sp)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.startMount(ctx, out.ID)
	if st, err := s.mounts.Status(out.ID); err == nil {
		out.Scan = s.applyStatus(out.Scan, st)
	}
	writeJSON(w, http.StatusCreated, mountResponse{Mount: out})
}

// startMount asks the manager to open a space just created and scan it.
// A failure is logged: the space exists, and the next start or a rescan
// opens it.
func (s *Server) startMount(ctx context.Context, id int64) {
	if err := s.mounts.Add(context.WithoutCancel(ctx), id); err != nil {
		s.logger.ErrorContext(ctx, "mounted space: start", "space", id, "error", err.Error())
	}
}

// updateMount: 200 mountResponse; 404 not_found.
func (s *Server) updateMount(w http.ResponseWriter, r *http.Request) {
	var req updateMountRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	var out adminMountJSON
	var showHidden bool
	err := s.withTx(ctx, func(q *store.Queries) error {
		sp, err := mountedSpace(ctx, q, chi.URLParam(r, "id"))
		if err != nil {
			return err
		}
		m, err := q.GetMount(ctx, sp.ID)
		if err != nil {
			return fmt.Errorf("get the mounts row of %d: %w", sp.ID, err)
		}
		fields := map[string]string{}
		name, readOnly := sp.Name, sp.ReadOnly
		showHidden = m.ShowHidden
		if req.Name != nil {
			name = *req.Name
			if code, err := checkMountName(ctx, q, name, sp.ID); err != nil {
				return err
			} else if code != "" {
				fields["name"] = code
			}
		}
		if req.Access != nil {
			if err := checkMountAccess(ctx, q, *req.Access, fields); err != nil {
				return err
			}
		}
		if len(fields) > 0 {
			return &apiError{status: http.StatusUnprocessableEntity, code: "validation",
				message: "Some fields are invalid.", fields: fields}
		}
		if req.ReadOnly != nil {
			readOnly = *req.ReadOnly
		}
		if req.ShowHidden != nil {
			showHidden = *req.ShowHidden
		}
		before, err := readSpaceAudit(ctx, q, sp.ID) // #277
		if err != nil {
			return err
		}
		if err := q.UpdateMountedSpace(ctx, store.UpdateMountedSpaceParams{Name: name, ReadOnly: readOnly, ID: sp.ID}); err != nil {
			return fmt.Errorf("update the mounted space %d: %w", sp.ID, err)
		}
		if err := q.SetMountShowHidden(ctx, store.SetMountShowHiddenParams{ShowHidden: showHidden, SpaceID: sp.ID}); err != nil {
			return fmt.Errorf("update the mounts row of %d: %w", sp.ID, err)
		}
		if req.Access != nil {
			if err := setMountAccess(ctx, q, sp.ID, *req.Access); err != nil {
				return err
			}
		}
		sp.Name, sp.ReadOnly = name, readOnly
		if err := s.auditMountSaved(ctx, q, r, audit.MountUpdate, before, sp.ID); err != nil { // #277
			return err
		}
		out, err = s.adminMount(ctx, q, sp)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	if err := s.mounts.Update(out.ID, out.ReadOnly, showHidden); err != nil {
		s.logger.ErrorContext(ctx, "mounted space: apply the changed flags", "space", out.ID, "error", err.Error())
	}
	writeJSON(w, http.StatusOK, mountResponse{Mount: out})
}

// removeMount: Mounts.Remove (the scan and the watcher stop first, so they
// write nothing more for this space), then DeleteMountedSpace. Orrby forgets
// the index, the access entries and the links; the folder and its .trash
// stay on the disk. 204; 409 mount_confirm.
func (s *Server) removeMount(w http.ResponseWriter, r *http.Request) {
	var req removeMountRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	sp, err := mountedSpace(ctx, s.q, chi.URLParam(r, "id"))
	if err == nil {
		err = errOrNil(confirmRemoval(req, sp.Name))
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	if err := s.mounts.Remove(sp.ID); err != nil && !errors.Is(err, space.ErrNoSuchMount) {
		s.logger.ErrorContext(ctx, "mounted space: stop before removal", "space", sp.ID, "error", err.Error())
	}
	// The index of a big space goes in short transactions first: one over
	// 100,000 nodes would hold the write lock past busy_timeout.
	if _, err := s.shrinkSpace(context.WithoutCancel(ctx), sp.ID); err != nil {
		s.writeTxError(w, r, err)
		return
	}
	err = s.withTx(ctx, func(q *store.Queries) error {
		n, err := q.DeleteMountedSpace(ctx, sp.ID)
		if err != nil {
			return fmt.Errorf("delete the mounted space %d: %w", sp.ID, err)
		}
		if n == 0 {
			return errNodeNotFound // removed by a concurrent request
		}
		return s.audit(ctx, q, r, mountEvent(audit.MountRemove, sp)) // #277
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// rescanMount: Mounts.Rescan. 202 mountResponse (scan.state scanning). An
// empty body is { confirmEmpty: false }.
func (s *Server) rescanMount(w http.ResponseWriter, r *http.Request) {
	var req rescanRequest
	if r.ContentLength != 0 && !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	sp, err := mountedSpace(ctx, s.q, chi.URLParam(r, "id"))
	if err == nil {
		if rerr := s.mounts.Rescan(sp.ID, req.ConfirmEmpty); rerr != nil {
			err = rescanError(rerr)
		}
	}
	var out adminMountJSON
	if err == nil {
		out, err = s.adminMount(ctx, s.q, sp)
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, mountResponse{Mount: out})
}

// rescanError maps an error of Mounts.Rescan: a space the manager does not
// hold (its root was refused) or an offline one is 503 space_offline.
func rescanError(err error) error {
	if errors.Is(err, space.ErrNoSuchMount) || errors.Is(err, space.ErrOffline) {
		return errSpaceOffline
	}
	if ae := mountError(err); ae != nil {
		return ae
	}
	return fmt.Errorf("rescan: %w", err)
}

// errOrNil keeps a nil *apiError from becoming a non-nil error.
func errOrNil(e *apiError) error {
	if e == nil {
		return nil
	}
	return e
}

// mountedSpace reads the mounted space whose id is in the URL; anything
// else is 404.
func mountedSpace(ctx context.Context, q *store.Queries, idParam string) (store.Space, error) {
	id, err := strconv.ParseInt(idParam, 10, 64)
	if err != nil {
		return store.Space{}, errNodeNotFound
	}
	sp, err := q.GetSpace(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !isMounted(sp)) {
		return store.Space{}, errNodeNotFound
	}
	if err != nil {
		return store.Space{}, fmt.Errorf("get space %d: %w", id, err)
	}
	return sp, nil
}

// fieldNested: the folder of a new mounted space holds, or sits inside, the
// folder of another one.
const fieldNested = "nested"

// checkMountPath judges the folder of a new mounted space: the path rules
// (setup.ResolveMount: directly under ORRBY_MOUNTS_DIR once resolved,
// apart from the data folder by path and by file identity, readable), then
// apart from every other mounted space: not the same folder (taken: same
// path, same resolved path, same identity), not inside or around one
// (nested: by resolved path, or its identity indexed as a folder of
// another space, which a bind mount of a subfolder gives). It returns the
// resolved path to save and the field code, "" if the path is fine.
func (s *Server) checkMountPath(ctx context.Context, q *store.Queries, p string) (string, string, error) {
	if p == "" {
		return "", auth.FieldRequired, nil
	}
	resolved, reason := setup.ResolveMount(p, s.mountsDir, s.dataDir)
	if reason != "" {
		return "", string(reason), nil
	}
	id, hasID := rootIdentity(resolved)
	rows, err := q.ListMounts(ctx)
	if err != nil {
		return "", "", fmt.Errorf("list the mounted spaces: %w", err)
	}
	for _, row := range rows {
		other := row.Space.RootPath.String
		if other == p || other == resolved {
			return "", auth.FieldTaken, nil
		}
		if r, err := filepath.EvalSymlinks(other); err == nil {
			if r == resolved {
				return "", auth.FieldTaken, nil
			}
			if space.Contains(r, resolved) || space.Contains(resolved, r) {
				return "", fieldNested, nil
			}
			if oid, ok := rootIdentity(r); ok && hasID && oid == id {
				return "", auth.FieldTaken, nil
			}
		}
		if !hasID {
			continue
		}
		if row.Mount.RootDev.Valid && row.Mount.RootIno.Valid &&
			uint64(row.Mount.RootDev.Int64) == id.Dev && uint64(row.Mount.RootIno.Int64) == id.Ino { //nolint:gosec // bits kept as is
			return "", auth.FieldTaken, nil
		}
		n, err := q.CountMountedDirsWithFileID(ctx, store.CountMountedDirsWithFileIDParams{
			SpaceID: row.Space.ID,
			FsDev:   sql.NullInt64{Int64: int64(id.Dev), Valid: true}, //nolint:gosec // bits kept as is
			FsIno:   sql.NullInt64{Int64: int64(id.Ino), Valid: true}, //nolint:gosec // bits kept as is
		})
		if err != nil {
			return "", "", fmt.Errorf("look for the folder in space %d: %w", row.Space.ID, err)
		}
		if n > 0 {
			return "", fieldNested, nil
		}
	}
	return resolved, "", nil
}

// rootIdentity is the file identity of a folder, ok false when unknown.
func rootIdentity(p string) (space.FileID, bool) {
	fi, err := os.Stat(p)
	if err != nil {
		return space.FileID{}, false
	}
	return space.FileIDOf(fi)
}

// checkMountName judges the name of a mounted space: a valid file name, at
// most mountNameMax bytes, not the name of another mounted space (but the
// one with id except).
func checkMountName(ctx context.Context, q *store.Queries, name string, except int64) (string, error) {
	if len(name) > mountNameMax {
		return auth.FieldTooLong, nil
	}
	if code := files.ValidateName(name); code != "" {
		return code, nil
	}
	rows, err := q.ListMountedSpaceNames(ctx)
	if err != nil {
		return "", fmt.Errorf("list the mounted spaces: %w", err)
	}
	for _, row := range rows {
		if row.ID != except && strings.EqualFold(row.Name, name) {
			return auth.FieldTaken, nil
		}
	}
	return "", nil
}

// checkMountAccess judges the access list of a mounted space into fields:
// each user must exist, each level be read or write.
func checkMountAccess(ctx context.Context, q *store.Queries, list []mountAccessJSON, fields map[string]string) error {
	for i, a := range list {
		key := "access." + strconv.Itoa(i) + "."
		if a.Level != access.Read.String() && a.Level != access.Write.String() {
			fields[key+"level"] = auth.FieldInvalid
		}
		_, err := q.GetUserByID(ctx, a.UserID)
		if errors.Is(err, sql.ErrNoRows) {
			fields[key+"userId"] = auth.FieldInvalid
		} else if err != nil {
			return fmt.Errorf("get user %d: %w", a.UserID, err)
		}
	}
	return nil
}

// setMountAccess makes the user entries at the root of a mounted space
// exactly list (group entries are kept).
func setMountAccess(ctx context.Context, q *store.Queries, spaceID int64, list []mountAccessJSON) error {
	current, err := q.ListSpaceRootACL(ctx, spaceID)
	if err != nil {
		return fmt.Errorf("root access of space %d: %w", spaceID, err)
	}
	want := map[int64]string{}
	for _, a := range list {
		want[a.UserID] = a.Level
	}
	for _, e := range current {
		if _, keep := want[e.PrincipalID]; e.PrincipalType == "user" && !keep {
			if _, err := q.DeleteSpaceRootACL(ctx, store.DeleteSpaceRootACLParams{
				SpaceID: spaceID, PrincipalType: "user", PrincipalID: e.PrincipalID}); err != nil {
				return fmt.Errorf("remove the access of user %d: %w", e.PrincipalID, err)
			}
		}
	}
	for userID, level := range want {
		if err := q.SetSpaceRootACL(ctx, store.SetSpaceRootACLParams{
			SpaceID: spaceID, PrincipalType: "user", PrincipalID: userID, Level: level}); err != nil {
			return fmt.Errorf("give user %d access: %w", userID, err)
		}
	}
	return nil
}

// adminMount describes a mounted space for Administration > Storage: the
// saved scan of its mounts row, overlaid with what the manager knows now.
func (s *Server) adminMount(ctx context.Context, q *store.Queries, sp store.Space) (adminMountJSON, error) {
	m, err := q.GetMount(ctx, sp.ID)
	if err != nil {
		return adminMountJSON{}, fmt.Errorf("get the mounts row of %d: %w", sp.ID, err)
	}
	entries, err := q.ListSpaceRootACL(ctx, sp.ID)
	if err != nil {
		return adminMountJSON{}, fmt.Errorf("root access of space %d: %w", sp.ID, err)
	}
	list := []mountAccessJSON{}
	for _, e := range entries {
		if e.PrincipalType == "user" {
			list = append(list, mountAccessJSON{UserID: e.PrincipalID, Level: e.Level})
		}
	}
	scan := savedScan(m)
	st, err := s.mounts.Status(sp.ID)
	switch {
	case err == nil:
		scan = s.applyStatus(scan, st)
	case errors.Is(err, space.ErrOffline):
		scan.State = space.StateOffline
	}
	return adminMountJSON{ID: sp.ID, Name: sp.Name, Path: sp.RootPath.String, ReadOnly: sp.ReadOnly,
		ShowHidden: m.ShowHidden, Access: list, Scan: scan}, nil
}

// savedScan is the scan as the mounts row saved it.
func savedScan(m store.Mount) mountScanJSON {
	j := mountScanJSON{State: space.State(m.State), Files: m.Files, Dirs: m.Dirs, Bytes: m.Bytes,
		Skipped: map[string]int64{}, Watch: space.WatchOff, Error: m.Error,
		StartedAt: unixPtr(m.ScanStartedAt), FinishedAt: unixPtr(m.ScanFinishedAt)}
	_ = json.Unmarshal([]byte(m.Skipped), &j.Skipped) // a bad value shows as no skip
	return j
}

// applyStatus overlays the live status of the manager on a scan.
func (s *Server) applyStatus(j mountScanJSON, st space.Status) mountScanJSON {
	p := st.Progress
	j.State, j.Files, j.Dirs, j.Bytes, j.Error = p.State, p.Files, p.Dirs, p.Bytes, p.Error
	j.Skipped = map[string]int64{}
	for reason, n := range p.Skipped {
		j.Skipped[string(reason)] = n
	}
	j.StartedAt, j.FinishedAt = timePtr(p.StartedAt), timePtr(p.FinishedAt)
	j.Watch, j.Problem = st.Watch, st.RootProblem
	j.Offline = append([]string(nil), p.Offline...)
	if j.Watch == "" {
		j.Watch = space.WatchOff
	}
	return j
}

func unixPtr(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.Unix(v.Int64, 0).UTC()
	return &t
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}

// mountError maps the errors of a mounted space to their answers, nil for
// an error that is not one of them (an internal error).
//
// A refused root (space.RootError: is_data, contains_data, inside_data,
// not_under_mounts, unverified...) makes the space unusable as an offline
// one: 503 space_offline; Administration shows the reason (scan.problem).
func mountError(err error) *apiError {
	var re *space.RootError
	switch {
	case errors.Is(err, space.ErrOffline), errors.As(err, &re):
		return errSpaceOffline
	case errors.Is(err, space.ErrNoSafeRename):
		return errMountUnsafeFS
	case errors.Is(err, space.ErrTrashTaken):
		return errMountTrashTaken
	case errors.Is(err, space.ErrReadOnlyFS):
		return errMountReadOnlyFS
	case errors.Is(err, space.ErrReadOnly):
		return errForbidden
	case errors.Is(err, space.ErrExists):
		return errNameTaken
	case errors.Is(err, space.ErrNotFound):
		return errMountNotFound
	case errors.Is(err, space.ErrChanged):
		return errFileChanged
	case errors.Is(err, space.ErrSuspectEmpty):
		return errMountSuspectEmpty
	case errors.Is(err, space.ErrNotImplemented):
		return errNotImplemented
	}
	return nil
}

// confirmRemoval reports whether a removal names the space exactly.
func confirmRemoval(req removeMountRequest, name string) *apiError {
	if req.Confirm != name {
		return errMountConfirm
	}
	return nil
}
