package addon

import (
	"strings"
	"testing"
)

// The directory layer is granted by id, and cut by id (owner's decision,
// 2026-11-26): each refusal is a case.
func TestDirectoryOpAllowed(t *testing.T) {
	m := func(id string, caps ...string) Manifest { return Manifest{ID: id, Capabilities: caps} }
	all := []DirectoryOp{OpVerifyPassword, OpExternalLogin, OpApplySync, OpReportPasswordPolicy, OpResolveSIDs, OpRecordAdminAction}
	want := map[string][]DirectoryOp{
		"ldap":       {OpVerifyPassword, OpApplySync, OpReportPasswordPolicy, OpResolveSIDs, OpRecordAdminAction},
		"sso":        {OpExternalLogin},
		"ntfsimport": {OpResolveSIDs},
		"webdav":     nil,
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
