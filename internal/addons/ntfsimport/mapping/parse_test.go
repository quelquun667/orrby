package mapping

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func export(folders string) string {
	return `{"Format":"orrby-ntfs-rights","Version":1,"Folders":[` + folders + `]}`
}

func TestParseRefuses(t *testing.T) {
	var many strings.Builder
	for i := range MaxRules/2 + 1 {
		if i > 0 {
			many.WriteString(",")
		}
		fmt.Fprintf(&many, `{"Path":"f%d","AreAccessRulesProtected":false,"Rules":[{}]}`, i)
	}
	for _, c := range []struct{ name, in, want string }{
		{"too large", strings.Repeat(" ", MaxBytes+1), "larger than"},
		{"UTF-16", "\xff\xfe{", "UTF-16"},
		{"not JSON", "{", "not valid JSON"},
		{"another format", `{"Format":"x","Version":1}`, "not an export"},
		{"another version", `{"Format":"orrby-ntfs-rights","Version":2}`, "not an export"},
		{"too many rules", export(many.String()), "more than"},
		{"parent path", export(`{"Path":"..\\Windows","AreAccessRulesProtected":false}`), "plain relative"},
		{"inner parent", export(`{"Path":"a\\..\\..\\b","AreAccessRulesProtected":false}`), "plain relative"},
		{"absolute", export(`{"Path":"\\Windows","AreAccessRulesProtected":false}`), "plain relative"},
		{"empty segment", export(`{"Path":"a\\\\b","AreAccessRulesProtected":false}`), "plain relative"},
		{"drive", export(`{"Path":"C:\\Windows","AreAccessRulesProtected":false}`), "forbidden character"},
		{"stream", export(`{"Path":"a:stream","AreAccessRulesProtected":false}`), "forbidden character"},
		{"control character", export(`{"Path":"a\u0000b","AreAccessRulesProtected":false}`), "forbidden character"},
		{"twice", export(`{"Path":"A","AreAccessRulesProtected":false},{"Path":"a","AreAccessRulesProtected":false}`), "twice"},
		{"no protection flag", export(`{"Path":"A"}`), "AreAccessRulesProtected"},
	} {
		_, err := Parse(strings.NewReader(c.in))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error with %q", c.name, err, c.want)
		}
	}
}

func TestParseAccepts(t *testing.T) {
	in := "\xef\xbb\xbf" + export(`{"Path":"Projects\\2026","AreAccessRulesProtected":true,"Rules":[`+
		`{"Sid":"s-1-5-21-1-2-3-1107","Name":"CORP\\alex","FileSystemRights":"Modify, Synchronize","AccessControlType":"Allow","InheritanceFlags":"ContainerInherit, ObjectInherit","PropagationFlags":"None"},`+
		`{"Sid":"S-1-5-21-1-2-3-1108","FileSystemRights":2032127,"AccessControlType":"Audit","InheritanceFlags":3,"PropagationFlags":0},`+
		`{"Sid":"not a sid","FileSystemRights":2032127,"AccessControlType":0,"InheritanceFlags":3,"PropagationFlags":0},`+
		`{"Sid":"S-1-5-21-1-2-3-1109","FileSystemRights":2032127,"InheritanceFlags":3,"PropagationFlags":0},`+
		`{"Name":"CORP\\gone","Error":"Some or all identity references could not be translated."}`+
		`]},{"Path":"","AreAccessRulesProtected":false}`)
	e, err := Parse(bytes.NewReader([]byte(in)))
	if err != nil {
		t.Fatal(err)
	}
	f := e.Folders[0]
	if f.Path != "Projects/2026" || !f.Protected || len(f.Rules) != 5 || e.Folders[1].Path != "" {
		t.Fatalf("%+v", e.Folders)
	}
	if r := f.Rules[0]; r.SID != "S-1-5-21-1-2-3-1107" || r.Rights != Modify|Synchronize || r.Type != Allow ||
		r.Inheritance != ContainerInherit|ObjectInherit || r.Propagation != 0 || r.Invalid != "" {
		t.Errorf("rule 0: %+v", r)
	}
	for i, want := range []string{"AccessControlType", "not a SID", "AccessControlType: missing", "could not read"} {
		if r := f.Rules[i+1]; !strings.Contains(r.Invalid, want) {
			t.Errorf("rule %d: %q, want %q", i+1, r.Invalid, want)
		}
	}
	if f.Rules[1].SID == "" || f.Rules[2].SID != "" {
		t.Errorf("an invalid rule keeps its SID only when it has one: %+v", f.Rules[1:3])
	}
}

func TestClip(t *testing.T) {
	if got := clip(strings.Repeat("é", 200)); len(got) > maxNameBytes+len("…") || !strings.HasSuffix(got, "…") {
		t.Errorf("clip: %d bytes", len(got))
	}
	if got := clip("a\xffb"); got != "a\uFFFDb" {
		t.Errorf("clip: %q", got)
	}
}
