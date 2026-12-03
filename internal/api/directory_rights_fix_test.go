package api

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

// M2: a request made with an API token of an administrator is refused by
// the core itself (RequestPerson), whatever the addon checks.
func TestApplyRightsRefusesAnAPIToken(t *testing.T) {
	w := newAccessWorld(t)
	imp := rightsImport(w)
	imp.DryRun = true
	ctx := context.WithValue(t.Context(), sessionKey{}, &session{apiToken: true, user: w.admin})
	if _, err := w.srv.DirectoryLayer().ApplyRights(ctx, addon.UserID(w.admin.ID), imp); !errors.Is(err, addon.ErrRightsRefused) {
		t.Errorf("an API token: %v, want ErrRightsRefused", err)
	}
	if _, err := w.srv.DirectoryLayer().ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp); err != nil {
		t.Errorf("a session: %v", err)
	}
}

// F1: "docs" and "Docſ" (U+017F) name one folder: shown, never applied.
func TestApplyRightsRefusesTwoPathsOnOneFolder(t *testing.T) {
	w := newAccessWorld(t)
	d := w.srv.DirectoryLayer()
	imp := rightsImport(w)
	imp.Folders = append(imp.Folders[:3], addon.RightsFolder{Path: "Docſ", Entries: []addon.RightsEntry{
		{Principal: addon.Principal{Kind: "user", ID: w.kimID}, Level: access.Full}}})
	imp.DryRun = true
	rep, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp)
	if err != nil || len(rep.Conflicts) != 1 || !slices.Equal(rep.Conflicts[0], []string{"docs", "Docſ"}) {
		t.Fatalf("preview: %v %+v", err, rep.Conflicts)
	}
	before := rightsSnapshot(w)
	imp.DryRun, imp.Fingerprint = false, rep.Fingerprint
	if _, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp); !errors.Is(err, addon.ErrRightsBlocked) {
		t.Errorf("apply: %v, want ErrRightsBlocked", err)
	}
	if after := rightsSnapshot(w); !slices.Equal(before, after) {
		t.Errorf("a blocked import changed %v into %v", before, after)
	}
}

// M1: alex is denied reading docs but Staff (his group) gets write there:
// docs is locked instead, listed, and the journal names it (F2).
func TestApplyRightsLocksAFolderACapWouldExceed(t *testing.T) {
	w := newAccessWorld(t)
	d := w.srv.DirectoryLayer()
	imp := addon.RightsImport{SpaceID: 200, Folders: []addon.RightsFolder{{Path: "docs",
		Entries: []addon.RightsEntry{{Principal: addon.Principal{Kind: "group", ID: 1}, Level: access.Write}},
		Caps:    []addon.RightsEntry{{Principal: addon.Principal{Kind: "user", ID: w.alex.ID}, Level: access.None}}}}}
	imp.DryRun = true
	rep, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp)
	if err != nil || len(rep.Manual) != 1 || rep.Manual[0] != (addon.ManualFolder{Path: "docs", Reason: addon.ManualDenyViaGroup}) {
		t.Fatalf("preview: %v %+v", err, rep.Manual)
	}
	imp.DryRun, imp.Fingerprint = false, rep.Fingerprint
	if _, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp); err != nil {
		t.Fatal(err)
	}
	if got := aclOf(w, "docs"); len(got) != 0 || w.count(`SELECT inherit_acl FROM nodes WHERE id = 'docs'`) != 0 {
		t.Errorf("docs is not locked: %v", got)
	}
	if w.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.rights_imported'
		AND target_kind = 'node' AND target_id = 'docs' AND details LIKE '%"locked"%'`) != 1 {
		t.Error("the journal does not name the folder changed")
	}
}

// M3: with the box ticked, a root of the share without entry leaves the
// space root (its members) as it is.
func TestApplyRightsKeepsTheRootWhenTheShareRootIsEmpty(t *testing.T) {
	w := newAccessWorld(t)
	d := w.srv.DirectoryLayer()
	before := aclOf(w, "")
	imp := rightsImport(w)
	imp.Folders[0].Entries = nil
	imp.DryRun = true
	rep, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp)
	if err != nil || !rep.RootEmpty {
		t.Fatalf("preview: %v RootEmpty %v", err, rep.RootEmpty)
	}
	imp.DryRun, imp.Fingerprint = false, rep.Fingerprint
	if _, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp); err != nil {
		t.Fatal(err)
	}
	if after := aclOf(w, ""); len(before) == 0 || !slices.Equal(before, after) {
		t.Errorf("the space root went from %v to %v", before, after)
	}
}

// A Deny on a SID Orrby does not know (Manual "deny_unknown"): the core
// writes no entry on the folder and cuts its inheritance, and lists it.
func TestApplyRightsLocksAFolderWithADenyOnAnUnknownSID(t *testing.T) {
	w := newAccessWorld(t)
	d := w.srv.DirectoryLayer()
	imp := addon.RightsImport{SpaceID: 200, Folders: []addon.RightsFolder{{Path: "docs", Manual: "deny_unknown",
		Entries: []addon.RightsEntry{{Principal: addon.Principal{Kind: "group", ID: 1}, Level: access.Write}}}}}
	imp.DryRun = true
	rep, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp)
	if err != nil || len(rep.Manual) != 1 || rep.Manual[0] != (addon.ManualFolder{Path: "docs", Reason: "deny_unknown"}) {
		t.Fatalf("preview: %v %+v", err, rep.Manual)
	}
	imp.DryRun, imp.Fingerprint = false, rep.Fingerprint
	if _, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp); err != nil {
		t.Fatal(err)
	}
	if got := aclOf(w, "docs"); len(got) != 0 || w.count(`SELECT inherit_acl FROM nodes WHERE id = 'docs'`) != 0 {
		t.Errorf("docs is not locked: %v", got)
	}
}

// A locked folder's line says so, with the short code of the reason, and
// every line of the import carries the client's address.
func TestApplyRightsJournalsALockedFolderAndTheAddress(t *testing.T) {
	w := newAccessWorld(t)
	d := w.srv.DirectoryLayer()
	ctx := context.WithValue(t.Context(), clientIPKey{}, "203.0.113.7")
	imp := addon.RightsImport{SpaceID: 200, Folders: []addon.RightsFolder{
		{Path: "docs", Manual: "deny_group"},
		{Path: "Docs/Board", Entries: []addon.RightsEntry{{Principal: addon.Principal{Kind: "group", ID: 1}, Level: access.Read}}},
	}}
	imp.DryRun = true
	rep, err := d.ApplyRights(ctx, addon.UserID(w.admin.ID), imp)
	if err != nil {
		t.Fatal(err)
	}
	imp.DryRun, imp.Fingerprint = false, rep.Fingerprint
	if _, err := d.ApplyRights(ctx, addon.UserID(w.admin.ID), imp); err != nil {
		t.Fatal(err)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.rights_imported'
		AND target_label = 'docs' AND json_extract(details, '$.kind') = 'locked'
		AND json_extract(details, '$.reason') = 'deny_group'`); n != 1 {
		t.Errorf("%d locked lines for docs, want 1", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.rights_imported'
		AND target_label = 'Docs/Board' AND json_extract(details, '$.kind') = 'folder'
		AND json_extract(details, '$.reason') IS NULL`); n != 1 {
		t.Errorf("%d plain lines for Docs/Board, want 1", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.rights_imported'`); n != 3 {
		t.Errorf("%d lines, want 3", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.rights_imported' AND ip = '203.0.113.7'`); n != 3 {
		t.Errorf("%d lines with the address, want 3", n)
	}
}
