package addon

import (
	"strings"
	"testing"
)

// The directory layer is granted by id, and cut by id (owner's decision,
// 2026-11-26): each refusal is a case.
func TestDirectoryOpAllowed(t *testing.T) {
	m := func(id string, caps ...string) Manifest { return Manifest{ID: id, Capabilities: caps} }
	all := []DirectoryOp{OpVerifyPassword, OpExternalLogin, OpApplySync, OpReportPasswordPolicy, OpResolveSIDs, OpRecordAdminAction,
		OpSSOStatus, OpLinkByObjectID}
	want := map[string][]DirectoryOp{
		"ldap":       {OpVerifyPassword, OpApplySync, OpReportPasswordPolicy, OpResolveSIDs, OpRecordAdminAction},
		"sso":        {OpExternalLogin},
		"ntfsimport": {OpResolveSIDs},
		"webdav":     nil,
		"entra":      {OpApplySync, OpRecordAdminAction, OpSSOStatus, OpLinkByObjectID},
	}
	// entra never checks a password, signs in, reads SIDs nor applies rights.
	for _, op := range []DirectoryOp{OpVerifyPassword, OpExternalLogin, OpReportPasswordPolicy, OpResolveSIDs, OpApplyRights} {
		if DirectoryOpAllowed("entra", m("entra", CapDirectory), op) {
			t.Errorf("entra %s: allowed", op)
		}
	}
	for id, ops := range want {
		for _, op := range all {
			allowed := false
			for _, o := range ops {
				allowed = allowed || o == op
			}
			if got := DirectoryOpAllowed(id, m(id, CapDirectory), op); got != allowed {
				t.Errorf("%s %s: %v, want %v", id, op, got, allowed)
			}
			// Without the capability in its manifest, or under another id:
			// nothing.
			if DirectoryOpAllowed(id, m(id), op) {
				t.Errorf("%s %s without the capability: allowed", id, op)
			}
			if DirectoryOpAllowed(id, m("ldap", CapDirectory), op) && id != "ldap" {
				t.Errorf("%s %s with ldap's manifest: allowed", id, op)
			}
		}
	}
	if DirectoryAllowed("probe", m("probe", CapDirectory)) || !DirectoryAllowed("sso", m("sso", CapDirectory)) {
		t.Error("DirectoryAllowed does not follow the list of ids")
	}
}

// Validate refuses the directory capability to an addon outside the list.
func TestValidateRefusesDirectoryOutsideTheList(t *testing.T) {
	for _, id := range []string{"webdav", "notes", "ldapx"} {
		err := Validate(Manifest{ID: id, NameKey: "addon_" + id + "_name", DescriptionKey: "addon_" + id + "_description",
			Version: "1.0.0", Capabilities: []string{CapDirectory}}, nil)
		if err == nil || !strings.Contains(err.Error(), `capability "directory" is not granted`) {
			t.Errorf("%s: %v", id, err)
		}
	}
}

// TestDirectoryKindOf: only the Entra ID addon's id is of kind entra, byte
// for byte.
func TestDirectoryKindOf(t *testing.T) {
	for id, want := range map[string]string{
		"entra": DirectoryKindEntra, "ldap": DirectoryKindLDAP, "sso": DirectoryKindLDAP,
		"ntfsimport": DirectoryKindLDAP, "": DirectoryKindLDAP, "Entra": DirectoryKindLDAP,
	} {
		if got := DirectoryKindOf(id); got != want {
			t.Errorf("DirectoryKindOf(%q) = %q, want %q", id, got, want)
		}
	}
}

// TestTwoDirectories: one directory at a time (owner's decision, 2026-12-15).
func TestTwoDirectories(t *testing.T) {
	for _, tc := range []struct {
		ids  []string
		want bool
	}{
		{nil, false}, {[]string{}, false}, {[]string{"ldap"}, false}, {[]string{"entra"}, false},
		{[]string{"sso", "entra"}, false}, {[]string{"ldap", "ldap"}, false},
		{[]string{"ldap", "entra"}, true}, {[]string{"entra", "sso", "ldap"}, true},
	} {
		if got := TwoDirectories(tc.ids); got != tc.want {
			t.Errorf("TwoDirectories(%v) = %v, want %v", tc.ids, got, tc.want)
		}
	}
}

// TestCountsHeld: a held sync's journal line says it changed nothing, never
// the preview of what applying it would create.
func TestCountsHeld(t *testing.T) {
	r := SyncReport{Held: true, Created: 3, Conflicts: 2, GroupsCreated: 1}
	for k, n := range r.Counts() {
		if want := map[bool]int{true: 1, false: 0}[k == "held"]; n != want {
			t.Errorf("held %s = %d, want %d", k, n, want)
		}
	}
	if c := (SyncReport{Created: 3, Conflicts: 2}).Counts(); c["created"] != 3 || c["conflicts"] != 2 || c["held"] != 0 {
		t.Errorf("applied: %v", c)
	}
}
