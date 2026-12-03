package directory

import "testing"

// #9: the "To link" page offers only what can work. Link takes a local
// account or group (or one the SSO created), never one a sync made; a row
// whose SID another directory account carries can only be ignored.
func TestHeldByDirectoryAndSIDTaken(t *testing.T) {
	for _, c := range []struct {
		name     string
		wanted   string
		h        Holder
		held     bool
		sidTaken bool
	}{
		{"a local account holds the name", "tom", Holder{Name: "tom", Source: SourceLocal}, false, false},
		{"an account the SSO created", "tom", Holder{Name: "tom", Source: SourceOIDC}, false, false},
		{"a directory account of the same name", "emma", Holder{Name: "emma", Source: SourceLDAP, HasSID: true}, true, false},
		{"the same name, another case", "EMMA", Holder{Name: "emma", Source: SourceLDAP, HasSID: true}, true, false},
		{"a directory account carries the SID", "tom", Holder{Name: "emma", Source: SourceLDAP, HasSID: true}, true, true},
		{"a directory account without a SID", "tom", Holder{Name: "emma", Source: SourceLDAP}, true, false},
		{"a local account with another name", "tom", Holder{Name: "emma", Source: SourceLocal, HasSID: true}, false, false},
		{"nothing known", "tom", Holder{}, false, false},
	} {
		if got := HeldByDirectory(c.h); got != c.held {
			t.Errorf("%s: HeldByDirectory = %v", c.name, got)
		}
		if got := SIDTaken(c.wanted, c.h); got != c.sidTaken {
			t.Errorf("%s: SIDTaken = %v", c.name, got)
		}
	}
}
