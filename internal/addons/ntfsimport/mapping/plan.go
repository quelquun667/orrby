package mapping

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"github.com/quelquun667/orrby/internal/access"
)

// Principal is the Orrby user or group a SID stands for.
type Principal struct {
	Type access.PrincipalType
	ID   int64
	Name string
	// Inactive is "" for an account in use, InactiveDisabled or
	// InactiveMissing: such a principal is listed, never given rights.
	Inactive string
}

// Why a principal the directory knows is not given rights.
const (
	InactiveDisabled = "disabled" // the account is disabled
	InactiveMissing  = "missing"  // the last sync no longer found it
)

// Why a SID is listed in Plan.Unknown.
const (
	ReasonUnknown = "unknown" // the directory does not know it
	// ReasonLocal: an account of a machine (or of another domain): a
	// S-1-5-21-... SID whose domain part no known SID shares.
	ReasonLocal = "local"
)

// Resolver returns the principals the directory knows among sids. A SID it
// does not return is unknown: listed, never given rights.
type Resolver func(sids []string) map[string]Principal

// Code names what a warning is about.
type Code string

// Warning codes.
const (
	// A Deny rule: Orrby has no Deny. The rights it denies are taken off
	// the same SID's Allow rules on the folder; a Deny on a person also
	// caps that person on the folder (FolderPlan.Caps), which the core
	// checks against everything that would reach the person there (their
	// groups, the parents); a Deny on a group, or on a SID the directory
	// does not know (system accounts apart), makes the folder manual.
	WarnDeny Code = "deny"
	// A Deny rule on a folder that inherits, in Orrby, an entry of the same
	// principal from a parent: Orrby has no Deny, so that entry still
	// reaches the folder. The administrator decides.
	WarnDenyInherited Code = "deny_inherited"
	// A rule that does not reach the whole subtree (this folder only,
	// subfolders only, files only, inherit only, one level only): Orrby
	// rights always reach everything below, so it is not imported.
	WarnScope Code = "scope"
	// A system account (SYSTEM, CREATOR OWNER, BUILTIN\Administrators...):
	// ignored.
	WarnSystemSID Code = "system_sid"
	// A SID the directory does not know: listed, not imported.
	WarnUnknownSID Code = "unknown_sid"
	// Rights too narrow for any Orrby level (Traverse alone, Delete alone...).
	WarnNarrow Code = "narrow_rights"
	// Read and Write without Delete, imported as read: Orrby's write level
	// deletes and renames, which Windows does not grant here (owner's
	// decision, 2026-11-26). The admin may raise it by hand.
	WarnNoDelete Code = "no_delete"
	// A Deny on a group: it cannot be written member by member, so the
	// folder is not imported (FolderPlan.Manual) and is listed to be set
	// by hand.
	WarnDenyGroup Code = "deny_group"
	// An account the directory knows but that is disabled or missing from
	// the last sync: not imported (Warning.Detail is the reason).
	WarnInactive Code = "inactive_account"
	// A rule the file did not describe correctly: the folder is locked
	// (ManualInvalidRule).
	WarnInvalid Code = "invalid_rule"
)

// Warning tells the administrator what was not imported as is.
type Warning struct {
	Code   Code
	SID    string
	Name   string // the Windows name, for display
	Rights Rights // the rights of the rule, when it is about one
	Detail string
}

// Entry is one access entry to give on a folder.
type Entry struct {
	SID       string
	Principal Principal
	Level     access.Level
}

// FolderPlan is what importing does to one folder.
type FolderPlan struct {
	Path           string
	CutInheritance bool
	Entries        []Entry
	// Caps are the people a Deny names on this folder, each with the most
	// Windows leaves them (None when the Deny takes reading away, Read
	// when it takes writing or deleting away). Orrby gives a person the
	// highest level any of their entries gives (access.Effective): an own
	// entry never lowers what a group gives, so the core checks each cap
	// against the folder as it will be.
	Caps []Entry
	// Manual is why the folder is not imported, "" when it is: then its
	// entries are dropped and the core locks it (inheritance cut, no
	// entry) for an administrator to set by hand.
	Manual   string
	Warnings []Warning
}

// The reasons of FolderPlan.Manual.
const (
	ManualDenyGroup = "deny_group" // a Deny on a group
	// ManualDenyUnknown: a Deny on a SID the directory does not know (an
	// unsynced group, a machine account, a BUILTIN group not linked): its
	// members in Orrby would keep what another group gives them, which is
	// more than Windows.
	ManualDenyUnknown = "deny_unknown"
	// ManualInvalidRule: a rule the export does not describe correctly (no
	// SID, a malformed SID, an unreadable type). It may have been a Deny, so
	// the folder is locked: the import never gives more than Windows (owner's
	// decision, 2026-11-26).
	ManualInvalidRule = "invalid_rule"
)

// UnknownSID is a SID the directory does not know, with the folders that name
// it.
type UnknownSID struct {
	SID  string
	Name string
	// Reason is ReasonUnknown, ReasonLocal, InactiveDisabled or
	// InactiveMissing.
	Reason  string
	Folders []string
}

// Plan is the whole import, folder by folder.
type Plan struct {
	Folders []FolderPlan
	Unknown []UnknownSID
}

// Map turns an export into a plan. Several Allow rules of one SID on a folder
// add up, as Windows adds them up; the rights of its Deny rules are then
// taken off; the level comes from what is left. Two SIDs of one principal
// give it the higher of their two levels, each within Windows.
func Map(e *Export, resolve Resolver) Plan {
	want := map[string]bool{}
	for _, f := range e.Folders {
		for _, r := range f.Rules {
			if r.SID != "" && r.Invalid == "" {
				// An Allow on a system SID is never imported, so the
				// directory is not asked; a Deny on an administration
				// group is (Orrby may have a group linked to it).
				if _, sys := SystemName(r.SID); !sys || r.Type == Deny {
					if _, never := NeverPerson(r.SID); !never {
						want[r.SID] = true
					}
				}
			}
		}
	}
	var all map[string]Principal
	if len(want) > 0 {
		sids := make([]string, 0, len(want))
		for s := range want {
			sids = append(sids, s)
		}
		slices.Sort(sids)
		all = resolve(sids)
	}
	known := map[string]Principal{}
	domains := map[string]bool{}
	for sid, p := range all {
		domains[domainOf(sid)] = true
		if p.Inactive == "" {
			known[sid] = p
		}
	}

	var plan Plan
	unknown := map[string]*UnknownSID{}
	for _, f := range e.Folders {
		fp := mapFolder(f, known, unknown)
		capFolder(&fp, f, all)
		plan.Folders = append(plan.Folders, fp)
	}
	for _, u := range unknown {
		u.Reason = ReasonUnknown
		switch p, ok := all[u.SID]; {
		case ok:
			u.Reason = p.Inactive
		case strings.HasPrefix(u.SID, "S-1-5-21-") && !domains[domainOf(u.SID)]:
			u.Reason = ReasonLocal
		}
	}
	for i := range plan.Folders {
		for j, w := range plan.Folders[i].Warnings {
			if p, ok := all[w.SID]; ok && w.Code == WarnUnknownSID && p.Inactive != "" {
				plan.Folders[i].Warnings[j].Code, plan.Folders[i].Warnings[j].Detail = WarnInactive, p.Inactive
			}
		}
	}
	warnDenyInherited(&plan, known)

	for _, u := range unknown {
		plan.Unknown = append(plan.Unknown, *u)
	}
	slices.SortFunc(plan.Unknown, func(a, b UnknownSID) int { return strings.Compare(a.SID, b.SID) })
	return plan
}

func mapFolder(f Folder, known map[string]Principal, unknown map[string]*UnknownSID) FolderPlan {
	fp := FolderPlan{Path: f.Path, CutInheritance: f.Protected}
	allow := map[string]Rights{}
	deny := map[string]Rights{}
	names := map[string]string{}
	invalid := map[string]bool{}
	var order []string
	note := func(sid, name string) {
		if _, ok := names[sid]; !ok {
			order = append(order, sid)
			names[sid] = name
		}
		if names[sid] == "" {
			names[sid] = name
		}
	}

	for _, r := range f.Rules {
		name := r.Name
		if name == "" {
			name = wellKnownName(r.SID)
		}
		if r.Invalid != "" {
			fp.Warnings = append(fp.Warnings, Warning{Code: WarnInvalid, SID: r.SID, Name: name, Detail: r.Invalid})
			if r.SID != "" {
				invalid[r.SID] = true
			}
			if fp.Manual == "" {
				fp.Manual = ManualInvalidRule
			}
			continue
		}
		if sysName, sys := SystemName(r.SID); sys {
			if r.Name == "" {
				name = sysName
			}
			fp.Warnings = append(fp.Warnings, Warning{Code: WarnSystemSID, SID: r.SID, Name: name, Rights: r.Rights})
			continue
		}
		if r.Type == Deny {
			fp.Warnings = append(fp.Warnings, Warning{Code: WarnDeny, SID: r.SID, Name: name, Rights: r.Rights})
			deny[r.SID] |= r.Rights.expand()
			note(r.SID, name)
			continue
		}
		if scope := scopeProblem(r); scope != "" {
			fp.Warnings = append(fp.Warnings, Warning{Code: WarnScope, SID: r.SID, Name: name, Rights: r.Rights, Detail: scope})
			continue
		}
		allow[r.SID] |= r.Rights.expand()
		note(r.SID, name)
	}

	// A Deny reaches every SID of the person it names (SID history).
	deniedTo := map[Principal]Rights{}
	for sid, d := range deny {
		if p, ok := known[sid]; ok {
			deniedTo[key(p)] |= d
		}
	}
	best := map[Principal]Entry{}
	for _, sid := range order {
		granted, ok := allow[sid]
		if !ok || invalid[sid] {
			continue
		}
		name := names[sid]
		p, resolved := known[sid]
		rights := granted &^ deny[sid]
		if resolved {
			rights &^= deniedTo[key(p)]
		}
		level := rights.Level()
		if level == access.None {
			fp.Warnings = append(fp.Warnings, Warning{Code: WarnNarrow, SID: sid, Name: name, Rights: rights})
			continue
		}
		if level == access.Read && rights.has(Read|Write) && !rights.has(Delete) {
			fp.Warnings = append(fp.Warnings, Warning{Code: WarnNoDelete, SID: sid, Name: name, Rights: rights})
		}
		if !resolved {
			fp.Warnings = append(fp.Warnings, Warning{Code: WarnUnknownSID, SID: sid, Name: name, Rights: rights})
			u := unknown[sid]
			if u == nil {
				u = &UnknownSID{SID: sid, Name: name}
				unknown[sid] = u
			}
			u.Folders = append(u.Folders, f.Path)
			continue
		}
		if prev, ok := best[key(p)]; !ok || level > prev.Level {
			best[key(p)] = Entry{SID: sid, Principal: p, Level: level}
		}
	}
	for _, e := range best {
		fp.Entries = append(fp.Entries, e)
	}
	slices.SortFunc(fp.Entries, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(a.Principal.Type, b.Principal.Type), cmp.Compare(a.Principal.ID, b.Principal.ID))
	})
	return fp
}

// capFolder turns the Deny rules of f into caps for people and makes the
// folder manual for a Deny on a group. A Deny reaches every SID of the
// principal it names, active or not (an account enabled again later must
// not get more than Windows allows).
func capFolder(fp *FolderPlan, f Folder, all map[string]Principal) {
	caps := map[Principal]Entry{}
	for _, r := range f.Rules {
		if r.Type != Deny || r.Invalid != "" {
			continue
		}
		p, ok := all[r.SID]
		if !ok {
			// An account that is never a person (NeverPerson) is ignored. Any
			// other SID the directory does not know, BUILTIN\Administrators
			// included, may be a group whose members Orrby does know, and a
			// cap cannot name it: lock the folder (owner's decision,
			// 2026-11-26).
			if _, never := NeverPerson(r.SID); !never {
				if fp.Manual == "" {
					fp.Manual = ManualDenyUnknown
				}
				// This Deny locks the folder: it is no longer "a system
				// account, ignored" but a Deny rule that was not imported.
				for i := range fp.Warnings {
					if w := &fp.Warnings[i]; w.Code == WarnSystemSID && w.SID == r.SID {
						w.Code = WarnDeny
					}
				}
			}
			continue
		}
		if p.Type == access.Group {
			fp.Manual = ManualDenyGroup // outranks ManualDenyUnknown
			fp.Warnings = append(fp.Warnings, Warning{Code: WarnDenyGroup, SID: r.SID, Name: r.Name, Rights: r.Rights})
			continue
		}
		level := access.Read
		if r.Rights.expand()&(ReadData|ReadExtendedAttributes|ReadAttributes|ExecuteFile) != 0 {
			level = access.None
		}
		if prev, seen := caps[key(p)]; !seen || level < prev.Level {
			caps[key(p)] = Entry{SID: r.SID, Principal: p, Level: level}
		}
	}
	if fp.Manual != "" {
		fp.Entries, caps = nil, nil
	}
	for _, c := range caps {
		fp.Caps = append(fp.Caps, c)
	}
	slices.SortFunc(fp.Caps, func(a, b Entry) int { return cmp.Compare(a.Principal.ID, b.Principal.ID) })
}

// domainOf is the domain part of a S-1-5-21 SID (without its last number),
// or "" for another SID.
func domainOf(sid string) string {
	if !strings.HasPrefix(sid, "S-1-5-21-") {
		return ""
	}
	return sid[:strings.LastIndexByte(sid, '-')]
}

// key is a principal without its name, to compare principals.
func key(p Principal) Principal { return Principal{Type: p.Type, ID: p.ID} }

// Refusal codes: why a file cannot be applied, however it maps.
const (
	// RefuseErrors: the script could not read some folders (or skipped a
	// junction). What it could not read would inherit in Orrby what its
	// parent gets, above Windows when the folder is restricted.
	RefuseErrors = "export_errors"
	// RefuseIncomplete: the file does not say it covers the whole share
	// (an older script, or a file cut short): a folder deeper than the
	// file goes would inherit in Orrby what its parent gets.
	RefuseIncomplete = "export_incomplete"
)

// Refusals says why e cannot be applied (owner's decision, 2026-11-26): only
// a complete walk of the share, without an error, is. Preview still works.
func Refusals(e *Export) []string {
	out := []string{}
	if len(e.Errors) > 0 {
		out = append(out, RefuseErrors)
	}
	if !e.Complete {
		out = append(out, RefuseIncomplete)
	}
	return out
}

// scopeProblem says why a rule does not reach the folder and everything
// below it, or returns "". Orrby has no narrower scope, and a wider one would
// be above Windows.
func scopeProblem(r Rule) string {
	switch {
	case r.Propagation&InheritOnly != 0:
		return "inherit only: the rule does not apply to this folder itself"
	case r.Propagation&NoPropagateInherit != 0:
		return "one level only: the rule does not reach the folders below the next one"
	case r.Inheritance == 0:
		return "this folder only"
	case r.Inheritance&ObjectInherit == 0:
		return "this folder and subfolders, but not the files"
	case r.Inheritance&ContainerInherit == 0:
		return "this folder and files, but not the subfolders"
	}
	return ""
}

// warnDenyInherited flags a Deny whose principal still gets, through Orrby's
// inheritance, an entry imported on a parent folder.
func warnDenyInherited(plan *Plan, known map[string]Principal) {
	byPath := make(map[string]*FolderPlan, len(plan.Folders))
	for i := range plan.Folders {
		byPath[strings.ToLower(plan.Folders[i].Path)] = &plan.Folders[i]
	}
	for i := range plan.Folders {
		fp := &plan.Folders[i]
		var extra []Warning
		for _, w := range fp.Warnings {
			if w.Code != WarnDeny {
				continue
			}
			p, ok := known[w.SID]
			if !ok {
				continue
			}
			if from := inheritedFrom(fp, p, byPath); from != nil {
				extra = append(extra, Warning{
					Code: WarnDenyInherited, SID: w.SID, Name: w.Name, Rights: w.Rights,
					Detail: "the entry imported on " + display(from.Path) + " still reaches this folder",
				})
			}
		}
		fp.Warnings = append(fp.Warnings, extra...)
	}
}

func inheritedFrom(fp *FolderPlan, p Principal, byPath map[string]*FolderPlan) *FolderPlan {
	cur := fp
	for !cur.CutInheritance && cur.Path != "" {
		parent := path.Dir(cur.Path)
		if parent == "." {
			parent = ""
		}
		next, ok := byPath[strings.ToLower(parent)]
		if !ok {
			return nil
		}
		for _, e := range next.Entries {
			if e.Principal.Type == p.Type && e.Principal.ID == p.ID {
				return next
			}
		}
		cur = next
	}
	return nil
}

func display(p string) string {
	if p == "" {
		return "the share itself"
	}
	return p
}
