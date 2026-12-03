// Package mapping turns the NTFS rights of a Windows share, as exported by
// deploy/windows/Export-OrrbyRights.ps1, into a plan of Orrby access entries.
//
// It is pure: no database, no HTTP, no core package. The SIDs are resolved by
// a function the caller passes in. Its one rule above all others: an imported
// level is never above what Windows grants. When in doubt, the lower level.
package mapping

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/quelquun667/orrby/internal/access"
)

// Rights is a FileSystemRights mask.
//
// The names and values are those of the .NET enum
// System.Security.AccessControl.FileSystemRights:
// https://learn.microsoft.com/en-us/dotnet/api/system.security.accesscontrol.filesystemrights
// The generic rights (top four bits) and what they stand for on a file come
// from "File Security and Access Rights":
// https://learn.microsoft.com/en-us/windows/win32/fileio/file-security-and-access-rights
type Rights uint32

// FileSystemRights values (the aliases share a value: ReadData and
// ListDirectory, WriteData and CreateFiles, AppendData and CreateDirectories,
// ExecuteFile and Traverse).
const (
	ReadData                     Rights = 1
	WriteData                    Rights = 2
	AppendData                   Rights = 4
	ReadExtendedAttributes       Rights = 8
	WriteExtendedAttributes      Rights = 16
	ExecuteFile                  Rights = 32
	DeleteSubdirectoriesAndFiles Rights = 64
	ReadAttributes               Rights = 128
	WriteAttributes              Rights = 256
	Delete                       Rights = 65536
	ReadPermissions              Rights = 131072
	ChangePermissions            Rights = 262144
	TakeOwnership                Rights = 524288
	Synchronize                  Rights = 1048576

	// The combinations the enum names.
	Write          Rights = WriteData | AppendData | WriteExtendedAttributes | WriteAttributes   // 278
	Read           Rights = ReadData | ReadExtendedAttributes | ReadAttributes | ReadPermissions // 131209
	ReadAndExecute Rights = Read | ExecuteFile                                                   // 131241
	Modify         Rights = ReadAndExecute | Write | Delete                                      // 197055
	FullControl    Rights = 2032127

	// Generic rights: not in the enum, but Get-Acl shows them as a bare
	// number (268435456 for GENERIC_ALL), mostly on CREATOR OWNER.
	GenericAll     Rights = 0x10000000
	GenericExecute Rights = 0x20000000
	GenericWrite   Rights = 0x40000000
	GenericRead    Rights = 0x80000000
)

var rightNames = map[string]Rights{
	"readdata": ReadData, "listdirectory": ReadData,
	"writedata": WriteData, "createfiles": WriteData,
	"appenddata": AppendData, "createdirectories": AppendData,
	"readextendedattributes":  ReadExtendedAttributes,
	"writeextendedattributes": WriteExtendedAttributes,
	"executefile":             ExecuteFile, "traverse": ExecuteFile,
	"deletesubdirectoriesandfiles": DeleteSubdirectoriesAndFiles,
	"readattributes":               ReadAttributes,
	"writeattributes":              WriteAttributes,
	"write":                        Write,
	"delete":                       Delete,
	"readpermissions":              ReadPermissions,
	"read":                         Read,
	"readandexecute":               ReadAndExecute,
	"modify":                       Modify,
	"changepermissions":            ChangePermissions,
	"takeownership":                TakeOwnership,
	"synchronize":                  Synchronize,
	"fullcontrol":                  FullControl,
}

// expand replaces the generic rights by the file rights they stand for
// (FILE_ALL_ACCESS, FILE_GENERIC_READ, FILE_GENERIC_WRITE,
// FILE_GENERIC_EXECUTE).
func (r Rights) expand() Rights {
	out := r &^ (GenericAll | GenericExecute | GenericWrite | GenericRead)
	if r&GenericAll != 0 {
		out |= FullControl
	}
	if r&GenericRead != 0 {
		out |= Read | Synchronize
	}
	if r&GenericWrite != 0 {
		out |= Write | ReadPermissions | Synchronize
	}
	if r&GenericExecute != 0 {
		out |= ExecuteFile | ReadAttributes | ReadPermissions | Synchronize
	}
	return out
}

func (r Rights) has(want Rights) bool { return r&want == want }

// fullNeeds is what Orrby's full level needs: everything Windows calls
// FullControl but Synchronize, which grants nothing Orrby can do.
const fullNeeds = FullControl &^ Synchronize

// Level returns the highest Orrby level that stays within the rights, after
// the generic rights are expanded:
//   - FullControl: full;
//   - Read, Write and Delete together (Modify has them): write, since
//     Orrby's write level deletes and renames (owner's decision, 2026-11-26);
//   - Read without Write or without Delete (ReadAndExecute has it): read;
//   - Write without Read: drop (upload without seeing);
//   - anything narrower: none.
//
// A level needs every bit of the Windows right it stands for: a mask that
// lacks one of them gets the level below.
func (r Rights) Level() access.Level {
	r = r.expand()
	switch {
	case r.has(fullNeeds):
		return access.Full
	case r.has(Read | Write | Delete):
		return access.Write
	case r.has(Read):
		return access.Read
	case r.has(Write):
		return access.Drop
	}
	return access.None
}

// String names the rights the way PowerShell does ("Modify, Synchronize").
func (r Rights) String() string {
	if r == 0 {
		return "0"
	}
	named := []struct {
		name string
		r    Rights
	}{
		{"FullControl", FullControl}, {"Modify", Modify}, {"ReadAndExecute", ReadAndExecute},
		{"Read", Read}, {"Write", Write}, {"ReadData", ReadData}, {"WriteData", WriteData},
		{"AppendData", AppendData}, {"ReadExtendedAttributes", ReadExtendedAttributes},
		{"WriteExtendedAttributes", WriteExtendedAttributes}, {"ExecuteFile", ExecuteFile},
		{"DeleteSubdirectoriesAndFiles", DeleteSubdirectoriesAndFiles},
		{"ReadAttributes", ReadAttributes}, {"WriteAttributes", WriteAttributes},
		{"Delete", Delete}, {"ReadPermissions", ReadPermissions},
		{"ChangePermissions", ChangePermissions}, {"TakeOwnership", TakeOwnership},
		{"Synchronize", Synchronize}, {"GenericAll", GenericAll}, {"GenericExecute", GenericExecute},
		{"GenericWrite", GenericWrite}, {"GenericRead", GenericRead},
	}
	var parts []string
	left := r
	for _, n := range named {
		if left&n.r == n.r && left&n.r != 0 {
			parts = append(parts, n.name)
			left &^= n.r
		}
	}
	if left != 0 {
		parts = append(parts, strconv.FormatUint(uint64(left), 10))
	}
	return strings.Join(parts, ", ")
}

// ControlType is an AccessControlType: Allow (0) or Deny (1).
type ControlType uint8

// Access control types.
const (
	Allow ControlType = 0
	Deny  ControlType = 1
)

// Inheritance is an InheritanceFlags value.
type Inheritance uint8

// InheritanceFlags values.
const (
	ContainerInherit Inheritance = 1
	ObjectInherit    Inheritance = 2
)

// Propagation is a PropagationFlags value.
type Propagation uint8

// PropagationFlags values.
const (
	NoPropagateInherit Propagation = 1
	InheritOnly        Propagation = 2
)

// parseFlags reads an enum as ConvertTo-Json writes it: a number (signed or
// not, since FileSystemRights is an Int32 enum and GENERIC_READ is its sign
// bit), or text such as "Modify, Synchronize" or "268435456". max bounds the
// value; names maps the lower-case names.
func parseFlags(raw json.RawMessage, names map[string]uint32, max uint32) (uint32, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, fmt.Errorf("missing")
	}
	var text string
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &text); err != nil {
			return 0, err
		}
	} else {
		text = string(raw)
	}
	var v uint32
	for _, part := range strings.Split(text, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return 0, fmt.Errorf("empty name in %q", text)
		}
		if n, err := strconv.ParseInt(part, 10, 64); err == nil {
			switch {
			case n >= math.MinInt32 && n < 0:
				v |= uint32(int32(n)) // #nosec G115 -- range checked just above
			case n >= 0 && n <= math.MaxUint32:
				v |= uint32(n)
			default:
				return 0, fmt.Errorf("%d is out of range", n)
			}
			continue
		}
		bits, ok := names[strings.ToLower(part)]
		if !ok {
			return 0, fmt.Errorf("unknown name %q", part)
		}
		v |= bits
	}
	if v > max {
		return 0, fmt.Errorf("%d is out of range", v)
	}
	return v, nil
}

var (
	rightNames32 = func() map[string]uint32 {
		out := make(map[string]uint32, len(rightNames))
		for k, v := range rightNames {
			out[k] = uint32(v)
		}
		return out
	}()
	controlTypeNames = map[string]uint32{"allow": uint32(Allow), "deny": uint32(Deny)}
	inheritanceNames = map[string]uint32{"none": 0, "containerinherit": uint32(ContainerInherit), "objectinherit": uint32(ObjectInherit)}
	propagationNames = map[string]uint32{"none": 0, "nopropagateinherit": uint32(NoPropagateInherit), "inheritonly": uint32(InheritOnly)}
)
