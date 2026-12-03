package mapping

import (
	"regexp"
	"strings"
)

// The well-known SIDs, from "Well-known SIDs" and "Understand security
// identifiers":
// https://learn.microsoft.com/en-us/windows/win32/secauthz/well-known-sids
// https://learn.microsoft.com/en-us/windows-server/identity/ad-ds/manage/understand-security-identifiers

// systemSIDs are the accounts Windows itself uses, and that are never a
// person: SYSTEM, the service accounts, the CREATOR placeholders, the
// service families of systemPrefixes. Their rights describe the machine, not
// the people of the share, so they are never imported, and a Deny on one of
// them is ignored. It is the one list of the SIDs that are never a person.
var systemSIDs = map[string]string{
	"S-1-3-0":  `CREATOR OWNER`,
	"S-1-3-1":  `CREATOR GROUP`,
	"S-1-3-2":  `CREATOR OWNER SERVER`,
	"S-1-3-3":  `CREATOR GROUP SERVER`,
	"S-1-3-4":  `OWNER RIGHTS`,
	"S-1-5-6":  `NT AUTHORITY\SERVICE`,
	"S-1-5-9":  `NT AUTHORITY\ENTERPRISE DOMAIN CONTROLLERS`,
	"S-1-5-10": `NT AUTHORITY\SELF`,
	"S-1-5-18": `NT AUTHORITY\SYSTEM`,
	"S-1-5-19": `NT AUTHORITY\LOCAL SERVICE`,
	"S-1-5-20": `NT AUTHORITY\NETWORK SERVICE`,
}

// systemGroupSIDs are the administration groups of a Windows machine: their
// Allow rules describe the machine and are never imported, but they hold
// people, so a Deny on one is not ignored (it locks the folder unless Orrby
// has a group linked to it, see capFolder).
var systemGroupSIDs = map[string]string{
	"S-1-5-32-544": `BUILTIN\Administrators`,
	"S-1-5-32-548": `BUILTIN\Account Operators`,
	"S-1-5-32-549": `BUILTIN\Server Operators`,
	"S-1-5-32-550": `BUILTIN\Print Operators`,
	"S-1-5-32-551": `BUILTIN\Backup Operators`,
	"S-1-5-32-552": `BUILTIN\Replicator`,
}

// systemPrefixes are families of system SIDs: services (NT SERVICE\..., with
// TrustedInstaller), virtual machines, and application packages. They are
// never a person either.
var systemPrefixes = map[string]string{
	"S-1-5-80-": `NT SERVICE\*`,
	"S-1-5-83-": `NT VIRTUAL MACHINE\*`,
	"S-1-15-2-": `APPLICATION PACKAGE AUTHORITY\*`,
	"S-1-15-3-": `APPLICATION PACKAGE AUTHORITY\* (capability)`,
}

// broadSIDs are not system accounts: they stand for many people. They go to
// the resolver like any other SID (the directory may know a group for them);
// their name only helps the person who reads an unknown SID.
var broadSIDs = map[string]string{
	"S-1-1-0":      `Everyone`,
	"S-1-5-2":      `NT AUTHORITY\NETWORK`,
	"S-1-5-4":      `NT AUTHORITY\INTERACTIVE`,
	"S-1-5-7":      `NT AUTHORITY\ANONYMOUS LOGON`,
	"S-1-5-11":     `NT AUTHORITY\Authenticated Users`,
	"S-1-5-32-545": `BUILTIN\Users`,
	"S-1-5-32-546": `BUILTIN\Guests`,
}

var sidPattern = regexp.MustCompile(`^S-1-[0-9]{1,13}(-[0-9]{1,10}){1,15}$`)

// normalizeSID returns the SID in upper case ("s-1-5-18" is "S-1-5-18"), and
// false when it is not a SID.
func normalizeSID(s string) (string, bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	return s, sidPattern.MatchString(s)
}

// NeverPerson reports whether the SID is an account that is never a person
// (systemSIDs and systemPrefixes), and its name.
func NeverPerson(sid string) (string, bool) {
	if name, ok := systemSIDs[sid]; ok {
		return name, true
	}
	for prefix, name := range systemPrefixes {
		if strings.HasPrefix(sid, prefix) {
			return name, true
		}
	}
	return "", false
}

// SystemName returns the name of a system SID (an account that is never a
// person, or an administration group of the machine), and false when the SID
// is not one. A system SID is never given rights.
func SystemName(sid string) (string, bool) {
	if name, ok := NeverPerson(sid); ok {
		return name, true
	}
	name, ok := systemGroupSIDs[sid]
	return name, ok
}

// wellKnownName returns the Windows name of a well-known SID, or "".
func wellKnownName(sid string) string {
	if name, ok := SystemName(sid); ok {
		return name
	}
	return broadSIDs[sid]
}
