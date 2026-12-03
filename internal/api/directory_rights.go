package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
)

// ApplyRights is Directory.ApplyRights (#308), granted to ntfsimport only
// (addon.DirectoryOpAllowed).
func (d directoryLayer) ApplyRights(ctx context.Context, by addon.UserID, imp addon.RightsImport) (addon.RightsReport, error) {
	return d.s.applyRights(ctx, by, imp)
}

// applyRights previews or applies an import of rights in one transaction,
// by the rules of putNodeAccess: an enabled administrator, never by an API
// token (RequestPerson), who may manage each folder (access.MayManage),
// principals that exist (checkAccessEntries), an online mounted space.
// What each folder gets is directory.PlanRights's decision: the folder's
// own entries become the imported ones, and only them (a cut inheritance
// copies nothing from above, unlike putNodeAccess's "copy"); a manual
// folder, or one where a Deny's cap would be exceeded, is locked.
func (s *Server) applyRights(ctx context.Context, by addon.UserID, imp addon.RightsImport) (addon.RightsReport, error) {
	var rep addon.RightsReport
	paths := make([]string, 0, len(imp.Folders))
	named := map[string]bool{}
	for _, f := range imp.Folders {
		if named[f.Path] {
			return rep, fmt.Errorf("%w: the path %q twice", addon.ErrRightsInvalid, f.Path)
		}
		named[f.Path] = true
		paths = append(paths, f.Path)
	}
	err := s.withSQLTx(ctx, func(tx *sql.Tx, q *store.Queries) error {
		u, err := q.GetUserByID(ctx, int64(by))
		if errors.Is(err, sql.ErrNoRows) {
			return addon.ErrRightsRefused
		}
		if err != nil {
			return fmt.Errorf("read the administrator: %w", err)
		}
		// An API token is never an administrator (the core's rule).
		u = RequestPerson(ctx, u)
		if !u.IsAdmin || u.Disabled {
			return addon.ErrRightsRefused
		}
		sp, err := q.GetSpace(ctx, imp.SpaceID)
		if errors.Is(err, sql.ErrNoRows) {
			return addon.ErrRightsSpace
		}
		if err != nil {
			return fmt.Errorf("read space %d: %w", imp.SpaceID, err)
		}
		if sp.DeletedAt.Valid || spaceKind(sp) == access.Personal {
			return addon.ErrRightsSpace
		}
		if sp.Type == "mounted" {
			if _, err := s.openMount(sp.ID); err != nil {
				return fmt.Errorf("%w: offline", addon.ErrRightsSpace)
			}
		}
		st, err := readRightsState(ctx, tx, sp.ID)
		if err != nil {
			return err
		}
		folders := make([]directory.SpaceFolder, len(st.Folders))
		for i, f := range st.Folders {
			folders[i] = directory.SpaceFolder{ID: f.ID, ParentID: f.ParentID, Name: f.Name}
		}
		rep.Found, rep.Missing = directory.MatchFolders(folders, paths)
		rep.Fingerprint = directory.Fingerprint(sp.ID, st, imp.Folders, imp.ReplaceRoot)

		groupsOf := map[int64][]int64{}
		for _, id := range directory.CappedUsers(imp.Folders) {
			if groupsOf[id], err = q.ListUserGroupIDs(ctx, id); err != nil {
				return fmt.Errorf("read the groups of user %d: %w", id, err)
			}
		}
		plan := directory.PlanRights(st, rep.Found, imp.Folders, imp.ReplaceRoot, groupsOf)
		if plan.HasInvalid {
			return fmt.Errorf("%w: in %q", addon.ErrRightsInvalid, plan.Invalid)
		}
		rep.Manual, rep.Conflicts, rep.RootManual, rep.RootEmpty = plan.Manual, plan.Conflicts, plan.RootManual, plan.RootEmpty
		exists := principalExists(ctx, q)
		// changed are the writes that alter the folder's rights: the
		// journal names those only.
		changed := make([]directory.FolderWrite, 0, len(plan.Writes))
		for _, f := range plan.Writes {
			if _, err := checkAccessEntries(entryRequests(f.Entries), exists); err != nil {
				var ae *apiError
				if errors.As(err, &ae) {
					return fmt.Errorf("%w: in %q", addon.ErrRightsInvalid, f.Path)
				}
				return err
			}
			rep.Folders++
			rep.Entries += len(f.Entries)
			if st.Changes(f) {
				changed = append(changed, f)
			}
		}
		if imp.DryRun {
			return nil
		}
		if imp.Fingerprint != rep.Fingerprint {
			return addon.ErrRightsChanged
		}
		if plan.Blocked() {
			return addon.ErrRightsBlocked
		}
		for _, f := range plan.Writes {
			if err := s.importFolder(ctx, q, u, sp, f); err != nil {
				return err
			}
		}
		actor := audit.Actor{ID: u.ID, Name: u.Username}
		// s.audit puts the client's address of the request on each line, as
		// for every other action of an administrator.
		if err := s.audit(ctx, q, nil, audit.Event{At: s.now(), Actor: actor,
			Action:  audit.DirectoryRightsImported,
			Target:  audit.Target{Kind: audit.TargetSpace, ID: strconv.FormatInt(sp.ID, 10), Label: sp.Name},
			SpaceID: sp.ID, SpaceName: sp.Name,
			Details: map[string]any{"folders": rep.Folders, "count": rep.Entries}}); err != nil {
			return err
		}
		// The folders changed, one event each (the label is the path),
		// bounded by directory.AuditPaths: the journal's details hold
		// small facts only.
		paths := make([]string, len(changed))
		for i, f := range changed {
			paths[i] = f.Path
		}
		for i, label := range directory.AuditPaths(paths) {
			ev := audit.Event{At: s.now(), Actor: actor, Action: audit.DirectoryRightsImported,
				SpaceID: sp.ID, SpaceName: sp.Name, Details: map[string]any{"kind": "folder"}}
			w := changed[min(i, len(changed)-1)]
			switch {
			case i >= directory.MaxAuditPaths:
				ev.Target = audit.Target{Kind: audit.TargetSpace, ID: strconv.FormatInt(sp.ID, 10), Label: label}
				ev.Details = map[string]any{"count": len(changed) - directory.MaxAuditPaths}
			case w.Node == "":
				ev.Target = audit.Target{Kind: audit.TargetSpace, ID: strconv.FormatInt(sp.ID, 10), Label: "/"}
			default:
				ev.Target = audit.Target{Kind: audit.TargetNode, ID: w.Node, Label: label}
			}
			// A locked folder says so, with the reason's short code (the
			// journal page words it as the preview does).
			if w.Manual != "" && i < directory.MaxAuditPaths {
				ev.Details = map[string]any{"kind": "locked", "reason": w.Manual}
			}
			if err := s.audit(ctx, q, nil, ev); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return addon.RightsReport{}, err
	}
	return rep, nil
}

// importFolder replaces one folder's own entries, as putNodeAccess does,
// once access.MayManage lets u change them. At the space root (node "")
// an administrator manages the space's entries, as on the Spaces page.
func (s *Server) importFolder(ctx context.Context, q *store.Queries, u store.User, sp store.Space, f directory.FolderWrite) error {
	node := sql.NullString{}
	hidden := false
	if f.Node != "" {
		na, err := resolveAccessNode(ctx, q, u, f.Node)
		if err != nil {
			return fmt.Errorf("resolve folder %s: %w", f.Node, err)
		}
		if !mayManage(na) {
			return addon.ErrRightsRefused
		}
		node = sql.NullString{String: f.Node, Valid: true}
		hidden = na.Node.HiddenWithoutAccess
	}
	if f.Node == "" {
		return importRoot(ctx, q, sp.ID, f.Entries)
	}
	if err := q.DeleteNodeACL(ctx, store.DeleteNodeACLParams{SpaceID: sp.ID, NodeID: node}); err != nil {
		return fmt.Errorf("delete entries of %q: %w", f.Node, err)
	}
	for _, e := range f.Entries {
		if err := q.InsertNodeACL(ctx, store.InsertNodeACLParams{SpaceID: sp.ID, NodeID: node,
			PrincipalType: kindOf(e), PrincipalID: e.ID, Level: e.Level.String()}); err != nil {
			return fmt.Errorf("insert entry of %q: %w", f.Node, err)
		}
	}
	if _, err := q.SetNodeAccessFlags(ctx, store.SetNodeAccessFlagsParams{
		InheritAcl: !f.Cut, HiddenWithoutAccess: hidden, ID: f.Node}); err != nil {
		return fmt.Errorf("set flags of %s: %w", f.Node, err)
	}
	return nil
}

// importRoot replaces the entries at the space root by the queries of the
// Spaces page.
func importRoot(ctx context.Context, q *store.Queries, spaceID int64, entries []access.Entry) error {
	old, err := q.ListSpaceRootACL(ctx, spaceID)
	if err != nil {
		return fmt.Errorf("read the root entries of space %d: %w", spaceID, err)
	}
	for _, e := range old {
		if _, err := q.DeleteSpaceRootACL(ctx, store.DeleteSpaceRootACLParams{SpaceID: spaceID,
			PrincipalType: e.PrincipalType, PrincipalID: e.PrincipalID}); err != nil {
			return fmt.Errorf("delete a root entry of space %d: %w", spaceID, err)
		}
	}
	for _, e := range entries {
		if err := q.SetSpaceRootACL(ctx, store.SetSpaceRootACLParams{SpaceID: spaceID,
			PrincipalType: kindOf(e), PrincipalID: e.ID, Level: e.Level.String()}); err != nil {
			return fmt.Errorf("insert a root entry of space %d: %w", spaceID, err)
		}
	}
	return nil
}

func kindOf(e access.Entry) string {
	if e.Type == access.Group {
		return "group"
	}
	return "user"
}

// entryRequests turns entries back into the shape checkAccessEntries reads.
func entryRequests(entries []access.Entry) []accessEntryRequest {
	out := make([]accessEntryRequest, len(entries))
	for i, e := range entries {
		out[i].Principal.Kind = "user"
		if e.Type == access.Group {
			out[i].Principal.Kind = "group"
		}
		out[i].Principal.ID = e.ID
		out[i].Level = e.Level.String()
	}
	return out
}

// readRightsState reads what the fingerprint of an import covers: the
// space's live folders and all its access entries.
func readRightsState(ctx context.Context, tx *sql.Tx, spaceID int64) (directory.RightsState, error) {
	var st directory.RightsState
	rows, err := tx.QueryContext(ctx, `SELECT id, coalesce(parent_id, ''), name, inherit_acl, hidden_without_access
		FROM nodes WHERE space_id = ? AND is_dir = 1 AND deleted_at IS NULL`, spaceID)
	if err != nil {
		return st, fmt.Errorf("read the folders of space %d: %w", spaceID, err)
	}
	for rows.Next() {
		var f directory.StateFolder
		if err := rows.Scan(&f.ID, &f.ParentID, &f.Name, &f.Inherit, &f.Hidden); err != nil {
			_ = rows.Close()
			return st, fmt.Errorf("read a folder: %w", err)
		}
		st.Folders = append(st.Folders, f)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return st, fmt.Errorf("read the folders of space %d: %w", spaceID, err)
	}
	rows, err = tx.QueryContext(ctx, `SELECT coalesce(node_id, ''), principal_type, principal_id, level
		FROM acl_entries WHERE space_id = ?`, spaceID)
	if err != nil {
		return st, fmt.Errorf("read the entries of space %d: %w", spaceID, err)
	}
	for rows.Next() {
		var e directory.StateEntry
		if err := rows.Scan(&e.NodeID, &e.Kind, &e.ID, &e.Level); err != nil {
			_ = rows.Close()
			return st, fmt.Errorf("read an entry: %w", err)
		}
		st.Entries = append(st.Entries, e)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return st, fmt.Errorf("read the entries of space %d: %w", spaceID, err)
	}
	return st, nil
}
