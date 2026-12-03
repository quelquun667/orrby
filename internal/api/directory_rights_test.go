package api

import (
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

// rightsImport is an import on the access world's space 200, with the box
// "replace the root" on: the root gives
// Other read; "docs" (case aside) names kim twice, write then read; "Docs/
// Board" cuts inheritance and gives Staff drop; one path is not there.
func rightsImport(w *accessWorld) addon.RightsImport {
	return addon.RightsImport{SpaceID: 200, ReplaceRoot: true, Folders: []addon.RightsFolder{
		{Path: "", Entries: []addon.RightsEntry{{Principal: addon.Principal{Kind: "group", ID: 2}, Level: access.Read}}},
		{Path: "docs", Entries: []addon.RightsEntry{
			{Principal: addon.Principal{Kind: "user", ID: w.kimID}, Level: access.Write},
			{Principal: addon.Principal{Kind: "user", ID: w.kimID}, Level: access.Read},
		}},
		{Path: "Docs/Board", CutInheritance: true, Entries: []addon.RightsEntry{
			{Principal: addon.Principal{Kind: "group", ID: 1}, Level: access.Drop},
		}},
		{Path: "Missing/Folder", Entries: []addon.RightsEntry{
			{Principal: addon.Principal{Kind: "group", ID: 1}, Level: access.Full},
		}},
	}}
}

// aclOf lists a node's entries ("" the root) as "kind id level".
func aclOf(w *accessWorld, node string) []string {
	w.t.Helper()
	rows, err := w.db.QueryContext(w.t.Context(), `SELECT principal_type || ' ' || principal_id || ' ' || level
		FROM acl_entries WHERE space_id = 200 AND coalesce(node_id, '') = ? ORDER BY 1`, node)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// rightsSnapshot is every entry and inheritance flag of space 200.
func rightsSnapshot(w *accessWorld) []string {
	out := aclOf(w, "")
	for _, n := range []string{"docs", "board"} {
		out = append(out, n+":")
		out = append(out, aclOf(w, n)...)
	}
	out = append(out, "inherit:"+strconv.Itoa(w.count(`SELECT inherit_acl FROM nodes WHERE id = 'board'`)))
	return out
}

func TestApplyRightsPreviewChangesNothing(t *testing.T) {
	w := newAccessWorld(t)
	before := rightsSnapshot(w)
	rep, err := w.srv.DirectoryLayer().ApplyRights(t.Context(), addon.UserID(w.admin.ID),
		func() addon.RightsImport { i := rightsImport(w); i.DryRun = true; return i }())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Fingerprint == "" || rep.Folders != 3 || rep.Entries != 3 {
		t.Errorf("preview: %+v", rep)
	}
	if rep.Found[""] != "" || rep.Found["docs"] != "docs" || rep.Found["Docs/Board"] != "board" || len(rep.Found) != 3 {
		t.Errorf("found: %v", rep.Found)
	}
	if !slices.Equal(rep.Missing, []string{"Missing/Folder"}) {
		t.Errorf("missing: %v", rep.Missing)
	}
	if after := rightsSnapshot(w); !slices.Equal(before, after) {
		t.Errorf("a preview changed the rights: %v, then %v", before, after)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.rights_imported'`); n != 0 {
		t.Errorf("a preview wrote %d journal lines", n)
	}
}

func TestApplyRightsAppliesNeverAbove(t *testing.T) {
	w := newAccessWorld(t)
	d := w.srv.DirectoryLayer()
	imp := rightsImport(w)
	imp.DryRun = true
	prev, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp)
	if err != nil {
		t.Fatal(err)
	}
	imp.DryRun, imp.Fingerprint = false, prev.Fingerprint
	rep, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Folders != 3 || rep.Entries != 3 || rep.Fingerprint != prev.Fingerprint {
		t.Errorf("report: %+v", rep)
	}
	// The root's entries are the import's: Staff's write is gone.
	if got := aclOf(w, ""); !slices.Equal(got, []string{"group 2 read"}) {
		t.Errorf("root: %v", got)
	}
	// kim named twice keeps the lower level; alex's full is gone.
	if got := aclOf(w, "docs"); !slices.Equal(got, []string{"user " + strconv.FormatInt(w.kimID, 10) + " read"}) {
		t.Errorf("docs: %v", got)
	}
	// Board cuts inheritance and copies nothing from above: Staff drop
	// only, never kim's read nor Other's read inherited from Docs.
	if got := aclOf(w, "board"); !slices.Equal(got, []string{"group 1 drop"}) {
		t.Errorf("board: %v", got)
	}
	if w.count(`SELECT inherit_acl FROM nodes WHERE id = 'board'`) != 0 ||
		w.count(`SELECT hidden_without_access FROM nodes WHERE id = 'board'`) != 1 ||
		w.count(`SELECT inherit_acl FROM nodes WHERE id = 'docs'`) != 1 {
		t.Error("the flags of docs or board are wrong")
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.rights_imported' AND area = 'directory'
		AND actor_name = 'admin' AND space_id = 200 AND json_extract(details, '$.folders') = 3
		AND json_extract(details, '$.count') = 3`); n != 1 {
		t.Errorf("%d journal lines, want 1", n)
	}
	// The same preview is never played twice: the rights changed.
	if _, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp); !errors.Is(err, addon.ErrRightsChanged) {
		t.Errorf("replay: %v, want ErrRightsChanged", err)
	}
}

func TestApplyRightsRefusesAStalePreview(t *testing.T) {
	w := newAccessWorld(t)
	d := w.srv.DirectoryLayer()
	imp := rightsImport(w)
	imp.DryRun = true
	prev, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp)
	if err != nil {
		t.Fatal(err)
	}
	imp.DryRun, imp.Fingerprint = false, prev.Fingerprint
	for name, change := range map[string]func() func(){
		"an entry changed": func() func() {
			w.exec(`UPDATE acl_entries SET level = 'read' WHERE node_id = 'docs' AND principal_type = 'user'`)
			return func() {
				w.exec(`UPDATE acl_entries SET level = 'full' WHERE node_id = 'docs' AND principal_type = 'user'`)
			}
		},
		"a folder renamed": func() func() {
			w.exec(`UPDATE nodes SET name = 'Boards' WHERE id = 'board'`)
			return func() { w.exec(`UPDATE nodes SET name = 'Board' WHERE id = 'board'`) }
		},
		"the import changed": func() func() {
			imp.Folders[1].Entries[1].Level = access.Full
			return func() { imp.Folders[1].Entries[1].Level = access.Read }
		},
	} {
		undo := change()
		before := rightsSnapshot(w)
		if _, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp); !errors.Is(err, addon.ErrRightsChanged) {
			t.Errorf("%s: %v, want ErrRightsChanged", name, err)
		}
		if after := rightsSnapshot(w); !slices.Equal(before, after) {
			t.Errorf("%s: a stale apply changed %v into %v", name, before, after)
		}
		undo()
	}
	if _, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp); err != nil {
		t.Errorf("once all is back, the preview applies: %v", err)
	}
}

// An error in the middle (here on Board, the last folder written) applies
// nothing: the root and Docs keep their entries.
func TestApplyRightsIsOneTransaction(t *testing.T) {
	w := newAccessWorld(t)
	w.exec(`CREATE TRIGGER fail_board BEFORE INSERT ON acl_entries WHEN NEW.node_id = 'board'
		BEGIN SELECT RAISE(ABORT, 'boom'); END`)
	d := w.srv.DirectoryLayer()
	imp := rightsImport(w)
	imp.DryRun = true
	prev, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp)
	if err != nil {
		t.Fatal(err)
	}
	before := rightsSnapshot(w)
	imp.DryRun, imp.Fingerprint = false, prev.Fingerprint
	if _, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp); err == nil {
		t.Fatal("the failing insert went through")
	}
	if after := rightsSnapshot(w); !slices.Equal(before, after) {
		t.Errorf("half an import stayed: %v, then %v", before, after)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.rights_imported'`); n != 0 {
		t.Errorf("%d journal lines for an import that failed", n)
	}
}

func TestApplyRightsRefusals(t *testing.T) {
	w := newAccessWorld(t)
	d := w.srv.DirectoryLayer()
	preview := func(by int64, mod func(*addon.RightsImport)) error {
		imp := rightsImport(w)
		imp.DryRun = true
		mod(&imp)
		_, err := d.ApplyRights(t.Context(), addon.UserID(by), imp)
		return err
	}
	same := func(*addon.RightsImport) {}
	oldAdmin := w.createUser(w.adminC, "old_admin", true)
	w.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, oldAdmin)
	for _, c := range []struct {
		name string
		by   int64
		mod  func(*addon.RightsImport)
		want error
	}{
		{"not an administrator", w.alex.ID, same, addon.ErrRightsRefused},
		{"a disabled administrator", oldAdmin, same, addon.ErrRightsRefused},
		{"nobody", 0, same, addon.ErrRightsRefused},
		{"a personal space", w.admin.ID, func(i *addon.RightsImport) { i.SpaceID = w.alexSpace }, addon.ErrRightsSpace},
		{"no such space", w.admin.ID, func(i *addon.RightsImport) { i.SpaceID = 9999 }, addon.ErrRightsSpace},
		{"an unknown group", w.admin.ID, func(i *addon.RightsImport) { i.Folders[2].Entries[0].Principal.ID = 77 }, addon.ErrRightsInvalid},
		{"the level none", w.admin.ID, func(i *addon.RightsImport) { i.Folders[0].Entries[0].Level = access.None }, addon.ErrRightsInvalid},
		{"a level above full", w.admin.ID, func(i *addon.RightsImport) { i.Folders[0].Entries[0].Level = access.Full + 1 }, addon.ErrRightsInvalid},
		{"a path twice", w.admin.ID, func(i *addon.RightsImport) { i.Folders[3].Path = "docs" }, addon.ErrRightsInvalid},
	} {
		if err := preview(c.by, c.mod); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

// The root of the share replaces the root entries of the space only with
// the box ticked. Off, it is found and shown but nothing is written there
// and it counts for nothing; on, it replaces them. The box is part of the
// fingerprint, so a preview of one state never applies the other.
func TestApplyRightsRootChoice(t *testing.T) {
	for _, replace := range []bool{false, true} {
		w := newAccessWorld(t)
		d := w.srv.DirectoryLayer()
		rootBefore := aclOf(w, "")
		imp := rightsImport(w)
		imp.ReplaceRoot, imp.DryRun = replace, true
		prev, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp)
		if err != nil {
			t.Fatal(err)
		}
		if _, there := prev.Found[""]; !there {
			t.Errorf("replace %v: the root is not found in the preview: %v", replace, prev.Found)
		}
		wantFolders, wantEntries := 2, 2
		if replace {
			wantFolders, wantEntries = 3, 3
		}
		if prev.Folders != wantFolders || prev.Entries != wantEntries {
			t.Errorf("replace %v: preview counts %d folders, %d entries; want %d, %d",
				replace, prev.Folders, prev.Entries, wantFolders, wantEntries)
		}
		// The other state's fingerprint is refused, and changes nothing.
		other := imp
		other.DryRun, other.Fingerprint, other.ReplaceRoot = false, prev.Fingerprint, !replace
		before := rightsSnapshot(w)
		if _, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), other); !errors.Is(err, addon.ErrRightsChanged) {
			t.Errorf("replace %v: the other state's apply: %v, want ErrRightsChanged", replace, err)
		}
		if after := rightsSnapshot(w); !slices.Equal(before, after) {
			t.Errorf("replace %v: a refused apply changed the rights", replace)
		}
		imp.DryRun, imp.Fingerprint = false, prev.Fingerprint
		rep, err := d.ApplyRights(t.Context(), addon.UserID(w.admin.ID), imp)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Folders != wantFolders || rep.Entries != wantEntries {
			t.Errorf("replace %v: report %+v", replace, rep)
		}
		root := aclOf(w, "")
		if replace && !slices.Equal(root, []string{"group 2 read"}) {
			t.Errorf("replace on: the root is %v, want only the import's", root)
		}
		if !replace && !slices.Equal(root, rootBefore) {
			t.Errorf("replace off: the root went from %v to %v", rootBefore, root)
		}
		// The other folders are applied in both states.
		if got := aclOf(w, "board"); !slices.Equal(got, []string{"group 1 drop"}) {
			t.Errorf("replace %v: board is %v", replace, got)
		}
		if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.rights_imported'
			AND json_extract(details, '$.folders') = ` + strconv.Itoa(wantFolders)); n != 1 {
			t.Errorf("replace %v: %d journal lines with %d folders, want 1", replace, n, wantFolders)
		}
	}
}

// journalFolders lists the folder lines of the rights import, by target.
func journalFolders(w *accessWorld) []string {
	w.t.Helper()
	rows, err := w.db.QueryContext(w.t.Context(), `SELECT target_label FROM audit_log
		WHERE action = 'directory.rights_imported' AND json_extract(details, '$.kind') IS NOT NULL ORDER BY id`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// applyRights previews then applies imp.
func applyRights(w *accessWorld, imp addon.RightsImport) error {
	w.t.Helper()
	d := w.srv.DirectoryLayer()
	imp.DryRun = true
	prev, err := d.ApplyRights(w.t.Context(), addon.UserID(w.admin.ID), imp)
	if err != nil {
		return err
	}
	imp.DryRun, imp.Fingerprint = false, prev.Fingerprint
	_, err = d.ApplyRights(w.t.Context(), addon.UserID(w.admin.ID), imp)
	return err
}

// The journal names the folders whose rights change: the same file applied
// twice gives the space's line, then no folder line.
func TestApplyRightsJournalsOnlyTheFoldersThatChange(t *testing.T) {
	w := newAccessWorld(t)
	imp := rightsImport(w)
	if err := applyRights(w, imp); err != nil {
		t.Fatal(err)
	}
	if got := journalFolders(w); !slices.Equal(got, []string{"/", "docs", "Docs/Board"}) {
		t.Fatalf("first apply: folder lines %q", got)
	}
	if err := applyRights(w, imp); err != nil {
		t.Fatal(err)
	}
	if got := journalFolders(w); len(got) != 3 {
		t.Errorf("the second apply added folder lines: %q", got)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.rights_imported'
		AND json_extract(details, '$.folders') = 3`); n != 2 {
		t.Errorf("%d space lines, want 2 (one per apply)", n)
	}
	// One folder changes again: only it is named.
	imp.Folders[1].Entries = imp.Folders[1].Entries[:1]
	imp.Folders[1].Entries[0].Level = access.Full
	if err := applyRights(w, imp); err != nil {
		t.Fatal(err)
	}
	if got := journalFolders(w); !slices.Equal(got, []string{"/", "docs", "Docs/Board", "docs"}) {
		t.Errorf("third apply: folder lines %q", got)
	}
}
