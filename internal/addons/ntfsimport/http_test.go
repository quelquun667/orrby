package ntfsimport

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/ntfsimport/mapping"
)

// fakeDir knows two SIDs and records what ApplyRights was given.
type fakeDir struct {
	asked [][]string
	got   []addon.RightsImport
	err   error
	// report, when set, adds to each report (blocks, manual folders).
	report func(*addon.RightsReport)
}

func (d *fakeDir) ApplySync(context.Context, addon.Snapshot) (addon.SyncReport, error) {
	return addon.SyncReport{}, addon.ErrNoDirectory
}

func (d *fakeDir) ReportPasswordPolicy(context.Context, addon.PasswordPolicy) error {
	return addon.ErrNoDirectory
}

func (d *fakeDir) ResolveSIDs(_ context.Context, sids []string) (map[string]addon.Principal, error) {
	d.asked = append(d.asked, sids)
	out := map[string]addon.Principal{}
	for _, s := range sids {
		switch {
		case strings.HasSuffix(s, "-1104"):
			out[s] = addon.Principal{Kind: "group", ID: 3, Name: "Accounting"}
		case strings.HasSuffix(s, "-1105"):
			out[s] = addon.Principal{Kind: "user", ID: 4, Name: "alex"}
		}
	}
	return out, nil
}

func (d *fakeDir) ApplyRights(_ context.Context, _ addon.UserID, imp addon.RightsImport) (addon.RightsReport, error) {
	d.got = append(d.got, imp)
	if d.err != nil {
		return addon.RightsReport{}, d.err
	}
	rep := addon.RightsReport{Fingerprint: "fp1", Found: map[string]string{}}
	for _, f := range imp.Folders {
		if f.Path == "Inbox" {
			rep.Missing = append(rep.Missing, f.Path)
			continue
		}
		rep.Found[f.Path] = "n-" + f.Path
		if f.Path == "" && !imp.ReplaceRoot {
			continue // found, shown, not applied: as the core does
		}
		rep.Folders++
		rep.Entries += len(f.Entries)
	}
	if d.report != nil {
		d.report(&rep)
	}
	if !imp.DryRun && imp.Fingerprint != "fp1" {
		return addon.RightsReport{}, addon.ErrRightsChanged
	}
	return rep, nil
}

type fakeHost struct {
	caller addon.Account
	ok     bool
	dir    *fakeDir
}

func (h fakeHost) Caller(context.Context) (addon.Account, bool) { return h.caller, h.ok }
func (h fakeHost) Directory() (addon.Directory, error)          { return h.dir, nil }

func newTest(t *testing.T, acc addon.Account) (*Addon, *fakeDir, []byte) {
	t.Helper()
	share, err := os.ReadFile("mapping/testdata/share.json")
	if err != nil {
		t.Fatal(err)
	}
	dir := &fakeDir{}
	return &Addon{host: fakeHost{caller: acc, ok: acc.ID != 0, dir: dir}}, dir, share
}

var admin = addon.Account{ID: 1, Username: "admin", IsAdmin: true, Session: "s"}

func post(a *Addon, target string, body []byte) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPost, target, bytes.NewReader(body)))
	return rec
}

func TestPreviewThenApply(t *testing.T) {
	a, dir, share := newTest(t, admin)
	rec := post(a, "/preview?space=200", share)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	var p previewJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Fingerprint != "fp1" || len(p.Missing) != 1 || p.Missing[0] != "Inbox" || len(p.Unknown) == 0 {
		t.Errorf("preview: %+v", p)
	}
	var sawNoDelete, sawSystem bool
	for _, f := range p.Folders {
		if f.Path == "Inbox" && f.Found {
			t.Error("Inbox is not in the space")
		}
		for _, w := range f.Warnings {
			sawNoDelete = sawNoDelete || w.Code == "no_delete"
			sawSystem = sawSystem || w.Code == "system_sid"
		}
	}
	if !sawNoDelete || !sawSystem {
		t.Errorf("the warnings no_delete and system_sid are not shown: %+v", p.Folders)
	}
	if len(dir.got) != 1 || !dir.got[0].DryRun || dir.got[0].SpaceID != 200 {
		t.Fatalf("the core was asked %+v", dir.got)
	}
	// What goes to the core is the mapping's level, never above: the
	// Read+Write rule without Delete goes as read.
	for _, f := range dir.got[0].Folders {
		for _, e := range f.Entries {
			if e.Level > access.Full || e.Level <= access.None {
				t.Errorf("%q: level %v", f.Path, e.Level)
			}
			if f.Path == "Projects" && e.Principal.ID == 4 && e.Level != access.Read {
				t.Errorf("alex on Projects goes as %v, want read", e.Level)
			}
		}
	}

	share = complete(t, share)
	if rec := post(a, "/apply?space=200&fingerprint=old", share); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "rights_changed") {
		t.Errorf("stale apply: %d %s", rec.Code, rec.Body)
	}
	if rec := post(a, "/apply?space=200&fingerprint=fp1", share); rec.Code != http.StatusOK {
		t.Errorf("apply: %d %s", rec.Code, rec.Body)
	}
	if last := dir.got[len(dir.got)-1]; last.DryRun || last.Fingerprint != "fp1" {
		t.Errorf("apply sent %+v", last)
	}
}

func TestRefusals(t *testing.T) {
	_, _, share := newTest(t, admin)
	for _, c := range []struct {
		name   string
		acc    addon.Account
		target string
		body   []byte
		status int
	}{
		{"nobody", addon.Account{}, "/preview?space=200", share, http.StatusUnauthorized},
		{"not an admin", addon.Account{ID: 4, Session: "s"}, "/preview?space=200", share, http.StatusForbidden},
		{"an API token", addon.Account{ID: 1, Session: "abc", ByToken: true}, "/preview?space=200", share, http.StatusForbidden},
		{"an API token marked admin", addon.Account{ID: 1, IsAdmin: true, Session: "abc", ByToken: true}, "/preview?space=200", share, http.StatusForbidden},
		{"no space", admin, "/preview", share, http.StatusUnprocessableEntity},
		{"apply without fingerprint", admin, "/apply?space=200", share, http.StatusUnprocessableEntity},
		{"not JSON", admin, "/preview?space=200", []byte("hello"), http.StatusUnprocessableEntity},
		{"too large", admin, "/preview?space=200", bytes.Repeat([]byte(" "), mapping.MaxBytes+1), http.StatusRequestEntityTooLarge},
	} {
		a, dir, _ := newTest(t, c.acc)
		if rec := post(a, c.target, c.body); rec.Code != c.status {
			t.Errorf("%s: %d %s, want %d", c.name, rec.Code, rec.Body, c.status)
		}
		if len(dir.got) != 0 {
			t.Errorf("%s reached the core", c.name)
		}
	}
	for err, status := range map[error]int{
		addon.ErrRightsRefused: http.StatusForbidden, addon.ErrRightsSpace: http.StatusUnprocessableEntity,
		addon.ErrRightsInvalid: http.StatusUnprocessableEntity, addon.ErrNoDirectory: http.StatusServiceUnavailable,
	} {
		a, dir, _ := newTest(t, admin)
		dir.err = err
		if rec := post(a, "/preview?space=200", share); rec.Code != status {
			t.Errorf("%v: %d, want %d", err, rec.Code, status)
		}
	}
}

func TestManifestAsksTheDirectoryOnly(t *testing.T) {
	m := New().Manifest()
	if !addon.DirectoryOpAllowed(ID, m, addon.OpApplyRights) || !addon.DirectoryOpAllowed(ID, m, addon.OpResolveSIDs) {
		t.Error("ntfsimport is not granted ApplyRights and ResolveSIDs")
	}
	if addon.DirectoryOpAllowed(ID, m, addon.OpApplySync) {
		t.Error("ntfsimport may sync")
	}
	for _, other := range []string{"ldap", "sso", "notes"} {
		mm := m
		mm.ID = other
		if addon.DirectoryOpAllowed(other, mm, addon.OpApplyRights) {
			t.Errorf("%s may apply rights", other)
		}
	}
}

// The root of the share replaces the root entries of the space only when
// asked: the box is off by default, the root is shown in both cases, and
// the choice reaches the core on a preview and on an apply.
func TestRootChoice(t *testing.T) {
	for _, c := range []struct {
		name, query string
		replace     bool
	}{
		{"default", "", false},
		{"explicit off", "&replaceRoot=false", false},
		{"on", "&replaceRoot=true", true},
	} {
		a, dir, share := newTest(t, admin)
		rec := post(a, "/preview?space=200"+c.query, share)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: preview %d %s", c.name, rec.Code, rec.Body)
		}
		var p previewJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		var root *folderJSON
		for i := range p.Folders {
			if p.Folders[i].Path == "" {
				root = &p.Folders[i]
			}
		}
		if root == nil || !root.Found || len(root.Warnings) == 0 {
			t.Fatalf("%s: the root is not shown with its warnings: %+v", c.name, root)
		}
		if root.Kept == c.replace {
			t.Errorf("%s: kept = %v, want %v", c.name, root.Kept, !c.replace)
		}
		want := len(p.Folders) - len(p.Missing) // the folders found
		if !c.replace {
			want-- // the root is found but not applied
		}
		if p.FolderCount != want {
			t.Errorf("%s: %d folders counted, want %d", c.name, p.FolderCount, want)
		}
		if dir.got[0].ReplaceRoot != c.replace {
			t.Errorf("%s: preview asked ReplaceRoot=%v", c.name, dir.got[0].ReplaceRoot)
		}
		if rec := post(a, "/apply?space=200&fingerprint=fp1"+c.query, complete(t, share)); rec.Code != http.StatusOK {
			t.Fatalf("%s: apply %d %s", c.name, rec.Code, rec.Body)
		}
		if last := dir.got[len(dir.got)-1]; last.DryRun || last.ReplaceRoot != c.replace {
			t.Errorf("%s: apply sent %+v", c.name, last)
		}
	}
	a, dir, share := newTest(t, admin)
	if rec := post(a, "/preview?space=200&replaceRoot=maybe", share); rec.Code != http.StatusUnprocessableEntity || len(dir.got) != 0 {
		t.Errorf("a bad replaceRoot: %d, %d calls", rec.Code, len(dir.got))
	}
}

func (d *fakeDir) RecordAdminAction(context.Context, addon.DirectoryEvent) error { return nil }
