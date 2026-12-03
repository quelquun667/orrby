package ntfsimport

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// complete returns the file with Complete set and no error: a walk of the
// whole share, which alone may be applied (H1).
func complete(t *testing.T, share []byte) []byte {
	t.Helper()
	var f map[string]any
	if err := json.Unmarshal(share, &f); err != nil {
		t.Fatal(err)
	}
	f["Complete"], f["Errors"] = true, []any{}
	out, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// H1 (owner's decision, 2026-11-26): applying is refused for a file with
// errors or not complete, and the preview says why.
func TestApplyNeedsACompleteFile(t *testing.T) {
	_, _, share := newTest(t, admin)
	var f map[string]any
	if err := json.Unmarshal(complete(t, share), &f); err != nil {
		t.Fatal(err)
	}
	withErrors := func() []byte {
		f["Errors"] = []any{map[string]any{"Path": `HR\Payroll`, "Message": "denied"}}
		b, _ := json.Marshal(f)
		f["Errors"] = []any{}
		return b
	}()
	incomplete := func() []byte {
		delete(f, "Complete")
		b, _ := json.Marshal(f)
		f["Complete"] = true
		return b
	}()
	for name, c := range map[string]struct {
		body    []byte
		refusal string
	}{
		"errors":       {withErrors, "export_errors"},
		"not complete": {incomplete, "export_incomplete"},
	} {
		a, dir, _ := newTest(t, admin)
		rec := post(a, "/preview?space=200", c.body)
		var p previewJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%s: preview %d %s", name, rec.Code, rec.Body)
		}
		if !p.Blocked || len(p.Refusals) != 1 || p.Refusals[0] != c.refusal {
			t.Errorf("%s: preview blocked %v refusals %v", name, p.Blocked, p.Refusals)
		}
		rec = post(a, "/apply?space=200&fingerprint=fp1", c.body)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"export_incomplete"`) {
			t.Errorf("%s: apply %d %s", name, rec.Code, rec.Body)
		}
		if len(dir.got) != 1 {
			t.Errorf("%s: the apply reached the core (%d calls)", name, len(dir.got))
		}
	}
	a, _, _ := newTest(t, admin)
	rec := post(a, "/preview?space=200", complete(t, share))
	var p previewJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Blocked || len(p.Refusals) != 0 {
		t.Errorf("a complete file: %d blocked %v refusals %v", rec.Code, p.Blocked, p.Refusals)
	}
}

// The core's blocks (conflicts, a Deny at the root) reach the preview and
// make apply answer 422 blocked; manual folders and the caps go to the core.
func TestBlockedAndManual(t *testing.T) {
	a, dir, share := newTest(t, admin)
	dir.report = func(rep *addon.RightsReport) {
		rep.Conflicts = [][]string{{"Docs", "Docſ"}}
		rep.Manual = []addon.ManualFolder{{Path: "Accounting", Reason: "deny_group"}}
	}
	share = complete(t, share)
	rec := post(a, "/preview?space=200", share)
	var p previewJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if !p.Blocked || len(p.Conflicts) != 1 || len(p.Manual) != 1 || p.Manual[0].Reason != "deny_group" {
		t.Errorf("preview %+v", p)
	}
	dir.err = addon.ErrRightsBlocked
	rec = post(a, "/apply?space=200&fingerprint=fp1", share)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"blocked"`) {
		t.Errorf("apply %d %s", rec.Code, rec.Body)
	}
	// The fixture's "Accounting/Archive" denies the user alex (-1105 is a
	// user here): the cap goes to the core.
	var capped bool
	for _, f := range dir.got[0].Folders {
		capped = capped || (f.Path == "Accounting/Archive" && len(f.Caps) == 1 && f.Caps[0].Principal.ID == 4)
	}
	if !capped {
		t.Errorf("the cap of alex is not sent: %+v", dir.got[0].Folders)
	}
}
