package mapping

import (
	"encoding/json"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
)

// The enum values, checked against the numbers the Microsoft documentation
// prints, so that a typo in a constant cannot hide behind the constants built
// from it.
func TestRightsMatchTheDocumentation(t *testing.T) {
	for _, c := range []struct {
		name string
		got  Rights
		want uint32
	}{
		{"Write", Write, 278},
		{"Read", Read, 131209},
		{"ReadAndExecute", ReadAndExecute, 131241},
		{"Modify", Modify, 197055},
		{"FullControl", FullControl, 2032127},
		{"Synchronize", Synchronize, 1048576},
		{"ChangePermissions", ChangePermissions, 262144},
		{"TakeOwnership", TakeOwnership, 524288},
		{"Delete", Delete, 65536},
		{"DeleteSubdirectoriesAndFiles", DeleteSubdirectoriesAndFiles, 64},
	} {
		if uint32(c.got) != c.want {
			t.Errorf("%s = %d, the documentation says %d", c.name, c.got, c.want)
		}
	}
	// FullControl is every specific and standard right but ACCESS_SYSTEM_SECURITY.
	all := ReadData | WriteData | AppendData | ReadExtendedAttributes | WriteExtendedAttributes |
		ExecuteFile | DeleteSubdirectoriesAndFiles | ReadAttributes | WriteAttributes | Delete |
		ReadPermissions | ChangePermissions | TakeOwnership | Synchronize
	if all != FullControl {
		t.Errorf("the rights add up to %d, not FullControl", all)
	}
}

func TestLevel(t *testing.T) {
	for _, c := range []struct {
		name   string
		rights Rights
		want   access.Level
	}{
		{"FullControl", FullControl, access.Full},
		{"FullControl without Synchronize", FullControl &^ Synchronize, access.Full},
		{"GENERIC_ALL", GenericAll, access.Full},
		{"FullControl without TakeOwnership", FullControl &^ TakeOwnership, access.Write},
		{"FullControl without ChangePermissions", FullControl &^ ChangePermissions, access.Write},
		{"Modify", Modify, access.Write},
		{"Modify, Synchronize", Modify | Synchronize, access.Write},
		{"Modify and ChangePermissions", Modify | ChangePermissions, access.Write},
		{"Read, Write and Delete", Read | Write | Delete, access.Write},
		{"Read and Write without Delete", Read | Write, access.Read},
		{"Read, Write and DeleteSubdirectoriesAndFiles", Read | Write | DeleteSubdirectoriesAndFiles, access.Read},
		{"GENERIC_READ and GENERIC_WRITE (no DELETE)", GenericRead | GenericWrite, access.Read},
		{"Modify without Delete", Modify &^ Delete, access.Read},
		{"Modify without ReadPermissions", Modify &^ ReadPermissions, access.Drop},
		{"Modify without one write bit", Modify &^ WriteAttributes, access.Read},
		{"Write", Write, access.Drop},
		{"Write, Synchronize", Write | Synchronize, access.Drop},
		{"GENERIC_WRITE", GenericWrite, access.Drop},
		{"CreateFiles only", WriteData, access.None},
		{"Read", Read, access.Read},
		{"ReadAndExecute, Synchronize", ReadAndExecute | Synchronize, access.Read},
		{"GENERIC_READ", GenericRead, access.Read},
		{"Read without ReadPermissions", Read &^ ReadPermissions, access.None},
		{"ListDirectory only", ReadData, access.None},
		{"Traverse", ExecuteFile, access.None},
		{"GENERIC_EXECUTE", GenericExecute, access.None},
		{"Delete", Delete, access.None},
		{"ChangePermissions alone", ChangePermissions, access.None},
		{"Synchronize", Synchronize, access.None},
		{"nothing", 0, access.None},
	} {
		if got := c.rights.Level(); got != c.want {
			t.Errorf("%s (%d): %v, want %v", c.name, c.rights, got, c.want)
		}
	}
}

func TestParseRights(t *testing.T) {
	for _, c := range []struct {
		in   string
		want Rights
		bad  bool
	}{
		{`2032127`, FullControl, false},
		{`"FullControl"`, FullControl, false},
		{`"Modify, Synchronize"`, Modify | Synchronize, false},
		{`"modify,synchronize"`, Modify | Synchronize, false},
		{`"ReadAndExecute, Synchronize"`, ReadAndExecute | Synchronize, false},
		{`"ListDirectory, CreateFiles, Traverse"`, ReadData | WriteData | ExecuteFile, false},
		{`268435456`, GenericAll, false},
		{`"268435456"`, GenericAll, false},
		{`-2147483648`, GenericRead, false},
		{`"-1610612736"`, GenericRead | GenericExecute, false},
		{`4294967295`, Rights(^uint32(0)), false},
		{`4294967296`, 0, true},
		{`-2147483649`, 0, true},
		{`"Modify, Everything"`, 0, true},
		{`"Modify,"`, 0, true},
		{`""`, 0, true},
		{`null`, 0, true},
		{`1.5`, 0, true},
		{`true`, 0, true},
	} {
		v, err := parseFlags(json.RawMessage(c.in), rightNames32, ^uint32(0))
		if c.bad {
			if err == nil {
				t.Errorf("%s: accepted as %d", c.in, v)
			}
			continue
		}
		if err != nil || Rights(v) != c.want {
			t.Errorf("%s: %d, %v; want %d", c.in, v, err, c.want)
		}
	}
}

func TestParseSmallEnums(t *testing.T) {
	for _, c := range []struct {
		in    string
		names map[string]uint32
		max   uint32
		want  uint32
		bad   bool
	}{
		{`"Allow"`, controlTypeNames, 1, 0, false},
		{`"Deny"`, controlTypeNames, 1, 1, false},
		{`1`, controlTypeNames, 1, 1, false},
		{`2`, controlTypeNames, 1, 0, true},
		{`"Audit"`, controlTypeNames, 1, 0, true},
		{`"ContainerInherit, ObjectInherit"`, inheritanceNames, 3, 3, false},
		{`"None"`, inheritanceNames, 3, 0, false},
		{`4`, inheritanceNames, 3, 0, true},
		{`"InheritOnly"`, propagationNames, 3, 2, false},
		{`"NoPropagateInherit, InheritOnly"`, propagationNames, 3, 3, false},
	} {
		v, err := parseFlags(json.RawMessage(c.in), c.names, c.max)
		if c.bad != (err != nil) || (!c.bad && v != c.want) {
			t.Errorf("%s: %d, %v", c.in, v, err)
		}
	}
}

func TestRightsString(t *testing.T) {
	for _, c := range []struct {
		r    Rights
		want string
	}{
		{Modify | Synchronize, "Modify, Synchronize"},
		{FullControl, "FullControl"},
		{ReadAndExecute | Synchronize, "ReadAndExecute, Synchronize"},
		{GenericAll, "GenericAll"},
		{Delete | 1<<24, "Delete, 16777216"},
	} {
		if got := c.r.String(); got != c.want {
			t.Errorf("%d: %q, want %q", c.r, got, c.want)
		}
	}
}
