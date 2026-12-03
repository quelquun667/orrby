package ldap

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	goldap "github.com/go-ldap/ldap/v3"

	"github.com/quelquun667/orrby/internal/addon"
)

// What the directory says is data, never an instruction: every value is
// bounded and checked here, and again by the core.

// inChain is Active Directory's LDAP_MATCHING_RULE_IN_CHAIN: a member of
// the group or of any group nested in it, resolved by the domain
// controller.
const inChain = "1.2.840.113556.1.4.1941"

// Bounds of the expansion of nested groups on a server without the
// in-chain rule (plan v0.7 §1.2): 10 levels, and at most 1,000 groups read
// in one pass. A loop of groups is read once.
const (
	maxDepth      = 10
	maxGroupReads = 1000
)

var errGroupMissing = errors.New("ldap: a chosen group is not in the directory")

// reader reads one directory through a connection bound as the service
// account.
type reader struct {
	c   *goldap.Conn
	s   Settings
	now time.Time
	// reads counts the group entries read in this pass.
	reads int
	// missing counts the nested groups or members that could not be read
	// in this pass (a group made incomplete).
	missing int
	// cache holds the members of each group for the sign-ins outside AD;
	// nil for a sync, which reads everything again.
	cache *groupCache
}

// The bounds of the attributes kept (F3 of the review): an entry with a
// longer value is invalid.
const (
	maxDisplayNameBytes = 256
	maxEmailBytes       = 320
	maxSIDBytes         = 256
)

// oversized reports whether e holds a kept attribute longer than its
// bound: the entry is then invalid, never cut short.
func (r *reader) oversized(e *goldap.Entry) bool {
	return len(e.GetEqualFoldAttributeValue(r.s.DisplayNameAttr)) > maxDisplayNameBytes ||
		len(e.GetEqualFoldAttributeValue(r.s.EmailAttr)) > maxEmailBytes ||
		len(rawAttr(e, "objectSid")) > maxSIDBytes
}

// groupTTL is how long a sign-in outside AD trusts a group's members it
// read (F5 of the review).
const groupTTL = 5 * time.Minute

// groupCache is the members of each group (DN keys) as a sign-in last read
// them, outside AD.
type groupCache struct {
	mu     sync.Mutex
	groups map[string]cachedGroup
}

type cachedGroup struct {
	at      time.Time
	members map[string]bool
}

// get returns the members of dn read less than groupTTL before now.
func (c *groupCache) get(dn string, now time.Time) (map[string]bool, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	g, ok := c.groups[dnKey(dn)]
	if !ok || now.Before(g.at) || now.Sub(g.at) >= groupTTL {
		return nil, false
	}
	return g.members, true
}

func (c *groupCache) put(dn string, members map[string]bool, now time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.groups == nil {
		c.groups = map[string]cachedGroup{}
	}
	c.groups[dnKey(dn)] = cachedGroup{at: now, members: members}
}

// clear forgets every group: a sync and new settings start afresh.
func (c *groupCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.groups = nil
}

// userAttrs are the attributes of a person.
func (r *reader) userAttrs() []string {
	attrs := []string{r.s.IDAttr, r.s.UsernameAttr, r.s.DisplayNameAttr, r.s.EmailAttr}
	if r.s.Kind == KindAD {
		attrs = append(attrs, "objectSid", "userAccountControl", "accountExpires")
	} else if r.s.DisabledAttr != "" {
		attrs = append(attrs, r.s.DisabledAttr)
	}
	return attrs
}

// text returns a bounded, valid single-line text attribute.
func text(e *goldap.Entry, attr string) string {
	v := e.GetEqualFoldAttributeValue(attr)
	if len(v) > maxValueBytes || !utf8.ValidString(v) || hasControl(v) {
		return ""
	}
	return strings.TrimSpace(v)
}

// externalID is the entry's stable id: objectGUID in its usual text form,
// or entryUUID; "" when it has none.
func (r *reader) externalID(e *goldap.Entry) string {
	if strings.EqualFold(r.s.IDAttr, "objectGUID") {
		return guidString(rawAttr(e, "objectGUID"))
	}
	v := text(e, r.s.IDAttr)
	if len(v) > 64 {
		return ""
	}
	return strings.ToLower(v)
}

func rawAttr(e *goldap.Entry, name string) []byte {
	for _, a := range e.Attributes {
		if strings.EqualFold(a.Name, name) && len(a.ByteValues) > 0 {
			return a.ByteValues[0]
		}
	}
	return nil
}

// guidString formats a 16-byte objectGUID as Windows shows it (the first
// three fields little-endian); "" for any other length. Pure.
func guidString(b []byte) string {
	if len(b) != 16 {
		return ""
	}
	return fmt.Sprintf("%08x-%04x-%04x-%x-%x",
		binary.LittleEndian.Uint32(b[0:4]), binary.LittleEndian.Uint16(b[4:6]),
		binary.LittleEndian.Uint16(b[6:8]), b[8:10], b[10:16])
}

// SIDString turns a binary objectSid into its S-1-5-… form, "" when it is
// not a well-formed SID. A SID already in text form is returned checked.
// Pure.
func SIDString(b []byte) string {
	if s := string(b); strings.HasPrefix(s, "S-") {
		return checkSIDText(s)
	}
	if len(b) < 8 || b[0] != 1 {
		return ""
	}
	n := int(b[1])
	if n > 15 || len(b) != 8+4*n {
		return ""
	}
	var auth uint64
	for _, x := range b[2:8] {
		auth = auth<<8 | uint64(x)
	}
	var sb strings.Builder
	sb.WriteString("S-1-")
	sb.WriteString(strconv.FormatUint(auth, 10))
	for i := range n {
		sb.WriteByte('-')
		sb.WriteString(strconv.FormatUint(uint64(binary.LittleEndian.Uint32(b[8+4*i:])), 10))
	}
	return sb.String()
}

func checkSIDText(s string) string {
	parts := strings.Split(s, "-")
	if len(parts) < 3 || len(parts) > 18 || parts[0] != "S" || parts[1] != "1" {
		return ""
	}
	for _, p := range parts[2:] {
		if _, err := strconv.ParseUint(p, 10, 64); err != nil || p == "" || p[0] == '+' {
			return ""
		}
	}
	return s
}

// disabled reads the account's state: in AD, userAccountControl read as a
// whole number, then its ACCOUNTDISABLE bit (0x2), and accountExpires; an
// AD account without a readable userAccountControl is taken as disabled.
// Elsewhere, the DisabledAttr setting.
func (r *reader) disabled(e *goldap.Entry) bool {
	if r.s.Kind == KindAD {
		uac, err := strconv.ParseInt(strings.TrimSpace(e.GetEqualFoldAttributeValue("userAccountControl")), 10, 64)
		if err != nil || uac&0x2 != 0 {
			return true
		}
		return expired(e.GetEqualFoldAttributeValue("accountExpires"), r.now)
	}
	if r.s.DisabledAttr == "" {
		return false
	}
	for _, v := range e.GetEqualFoldAttributeValues(r.s.DisabledAttr) {
		v = strings.ToLower(strings.TrimSpace(v))
		if v != "" && v != "false" && v != "0" {
			return true
		}
	}
	return false
}

// expired reads accountExpires (100 ns since 1601, UTC): 0 and the largest
// int64 mean never; an unreadable value is taken as expired. Pure.
func expired(v string, now time.Time) bool {
	v = strings.TrimSpace(v)
	if v == "" {
		return false
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return true
	}
	if n <= 0 || n == 1<<63-1 {
		return false
	}
	const epochDelta = 116444736000000000 // 1601-01-01 to 1970-01-01, in 100 ns
	return n < epochDelta+now.UnixNano()/100
}

// toUser turns an entry into a person; false when it has no stable id or
// no username.
func (r *reader) toUser(e *goldap.Entry) (addon.DirectoryUser, bool) {
	u := addon.DirectoryUser{
		ExternalID:  r.externalID(e),
		Username:    text(e, r.s.UsernameAttr),
		DisplayName: text(e, r.s.DisplayNameAttr),
		Email:       text(e, r.s.EmailAttr),
		Disabled:    r.disabled(e),
	}
	if r.s.Kind == KindAD {
		u.SID = SIDString(rawAttr(e, "objectSid"))
	}
	return u, u.ExternalID != "" && u.Username != "" && !r.oversized(e)
}

// dnKey is the comparable form of a DN.
func dnKey(dn string) string {
	d, err := goldap.ParseDN(dn)
	if err != nil {
		return strings.ToLower(dn)
	}
	return strings.ToLower(d.String())
}

// group is one chosen group as read from the directory.
type group struct {
	dn      string
	info    addon.DirectoryGroup
	members map[string]*goldap.Entry // by dnKey
	// incomplete: a nested group or a member could not be read, so some
	// of its people may be missing (F4 of the review).
	incomplete bool
}

// readGroup reads a chosen group's own entry: errGroupMissing when it is
// not there.
func (r *reader) readGroup(dn string) (*goldap.Entry, error) {
	r.reads++
	if r.reads > maxGroupReads {
		return nil, errTooMany
	}
	attrs := []string{"cn", r.s.IDAttr, "objectSid", "objectClass", "member", "uniqueMember"}
	res, err := r.c.Search(goldap.NewSearchRequest(dn, goldap.ScopeBaseObject, goldap.NeverDerefAliases,
		1, 10, false, "(objectClass=*)", attrs, nil))
	if goldap.IsErrorWithCode(err, goldap.LDAPResultNoSuchObject) || (err == nil && len(res.Entries) != 1) {
		return nil, errGroupMissing
	}
	if err != nil {
		return nil, err
	}
	return res.Entries[0], nil
}

// members returns the people of a group, nested groups included.
func (r *reader) members(dn string, users map[string]*goldap.Entry) (*group, error) {
	e, err := r.readGroup(dn)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, dn)
	}
	g := &group{dn: e.DN, members: map[string]*goldap.Entry{}}
	g.info = addon.DirectoryGroup{ExternalID: r.externalID(e), Name: text(e, "cn"), SID: SIDString(rawAttr(e, "objectSid"))}
	if r.s.Kind != KindAD {
		g.info.SID = ""
	}
	if g.info.Name == "" {
		g.info.Name = firstRDN(e.DN)
	}
	if r.s.Kind == KindAD {
		filter := "(&" + r.s.UserFilter + "(memberOf:" + inChain + ":=" + goldap.EscapeFilter(e.DN) + "))"
		entries, err := searchAll(r.c, goldap.NewSearchRequest(r.s.UserBase, goldap.ScopeWholeSubtree,
			goldap.NeverDerefAliases, 0, 30, false, filter, r.userAttrs(), nil), maxEntries)
		if err != nil {
			return nil, err
		}
		for _, m := range entries {
			g.members[dnKey(m.DN)] = m
		}
		return g, nil
	}
	before := r.missing
	if err := r.expand(e, users, g.members, map[string]bool{dnKey(e.DN): true}, 0); err != nil {
		return nil, err
	}
	g.incomplete = r.missing > before
	return g, nil
}

// expand walks member and uniqueMember on a server without the in-chain
// rule: a member DN that is a person of users is kept, any other is read
// as a possible nested group, at most maxDepth levels down, each group
// once (a loop ends there).
func (r *reader) expand(e *goldap.Entry, users, into map[string]*goldap.Entry, seen map[string]bool, depth int) error {
	var dns []string
	dns = append(dns, e.GetEqualFoldAttributeValues("member")...)
	for _, v := range e.GetEqualFoldAttributeValues("uniqueMember") {
		if i := strings.LastIndex(v, "#'"); i > 0 {
			v = v[:i]
		}
		dns = append(dns, v)
	}
	for _, m := range dns {
		k := dnKey(m)
		if u, ok := users[k]; ok {
			into[k] = u
			continue
		}
		if seen[k] || depth+1 >= maxDepth {
			continue
		}
		seen[k] = true
		sub, err := r.readGroup(m)
		if errors.Is(err, errGroupMissing) {
			// A member that is gone, or that the account may not read: its
			// people may be missing, so the group is incomplete.
			r.missing++
			continue
		}
		if err != nil {
			return err
		}
		if err := r.expand(sub, users, into, seen, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func firstRDN(dn string) string {
	d, err := goldap.ParseDN(dn)
	if err != nil || len(d.RDNs) == 0 || len(d.RDNs[0].Attributes) == 0 {
		return ""
	}
	v := d.RDNs[0].Attributes[0].Value
	if len(v) > maxValueBytes || hasControl(v) {
		return ""
	}
	return v
}

// allUsers reads every person under the base, for the expansion on a
// server without the in-chain rule.
func (r *reader) allUsers() (map[string]*goldap.Entry, error) {
	entries, err := searchAll(r.c, goldap.NewSearchRequest(r.s.UserBase, goldap.ScopeWholeSubtree,
		goldap.NeverDerefAliases, 0, 30, false, r.s.UserFilter, r.userAttrs(), nil), maxEntries)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*goldap.Entry, len(entries))
	for _, e := range entries {
		out[dnKey(e.DN)] = e
	}
	return out, nil
}

// snapshot reads the people of the chosen groups and of the admin group,
// and the chosen groups. It says nothing it did not read: any error
// returns no snapshot, so that an unreachable directory never reads as
// gone accounts.
func (r *reader) snapshot() (addon.Snapshot, error) {
	var users map[string]*goldap.Entry
	if r.s.Kind != KindAD {
		var err error
		if users, err = r.allUsers(); err != nil {
			return addon.Snapshot{}, err
		}
	}
	people := map[string]*goldap.Entry{}
	// The core reads the admin role only when an admin group is set
	// (decision 4 of #311).
	snap := addon.Snapshot{AdminGroupSet: r.s.AdminGroup != ""}
	for _, dn := range r.s.Groups {
		g, err := r.members(dn, users)
		if err != nil {
			return addon.Snapshot{}, err
		}
		for k, e := range g.members {
			people[k] = e
		}
		if g.incomplete {
			// An invalid entry: the core holds the whole sync (decision 9
			// of #311) rather than take people out of the group.
			snap.Groups = append(snap.Groups, addon.DirectoryGroup{Name: g.info.Name})
			continue
		}
		if g.info.ExternalID == "" {
			continue
		}
		seen := map[string]bool{}
		for _, e := range g.members {
			if u, ok := r.toUser(e); ok && !seen[u.ExternalID] {
				seen[u.ExternalID] = true
				g.info.Members = append(g.info.Members, u.ExternalID)
			}
		}
		snap.Groups = append(snap.Groups, g.info)
	}
	admins := map[string]bool{}
	if r.s.AdminGroup != "" {
		g, err := r.members(r.s.AdminGroup, users)
		if err != nil {
			return addon.Snapshot{}, err
		}
		for k, e := range g.members {
			people[k] = e
			admins[k] = true
		}
		if g.incomplete {
			snap.Groups = append(snap.Groups, addon.DirectoryGroup{Name: g.info.Name})
		}
	}
	if len(people) > maxEntries {
		return addon.Snapshot{}, errTooMany
	}
	seen := map[string]bool{}
	for k, e := range people {
		if r.oversized(e) {
			// An invalid entry, which the core counts and holds the sync
			// for: never a person cut short, nor one left out.
			snap.Users = append(snap.Users, addon.DirectoryUser{})
			continue
		}
		u, ok := r.toUser(e)
		if !ok || seen[u.ExternalID] {
			continue
		}
		seen[u.ExternalID] = true
		u.Admin = admins[k]
		snap.Users = append(snap.Users, u)
	}
	return snap, nil
}

// membership says whether the person of dn is in a chosen group and in
// the admin group, for a sign-in.
func (r *reader) membership(dn string) (member, admin bool, err error) {
	if r.s.Kind == KindAD {
		in := func(groups []string) (bool, error) {
			if len(groups) == 0 {
				return false, nil
			}
			var f strings.Builder
			f.WriteString("(|")
			for _, g := range groups {
				f.WriteString("(memberOf:" + inChain + ":=" + goldap.EscapeFilter(g) + ")")
			}
			f.WriteString(")")
			res, err := r.c.Search(goldap.NewSearchRequest(dn, goldap.ScopeBaseObject, goldap.NeverDerefAliases,
				1, 10, false, f.String(), []string{"1.1"}, nil))
			if err != nil {
				return false, err
			}
			return len(res.Entries) == 1, nil
		}
		if member, err = in(r.s.Groups); err != nil {
			return false, false, err
		}
		if r.s.AdminGroup != "" {
			admin, err = in([]string{r.s.AdminGroup})
		}
		return member || admin, admin, err
	}
	// Elsewhere the groups are expanded against every person of the base,
	// as a sync does: every person of the base is read, within the bounds.
	sets, err := r.memberSets()
	if err != nil {
		return false, false, err
	}
	k := dnKey(dn)
	return sets.members[k] || sets.admins[k], sets.admins[k], nil
}

// memberSets are the DN keys of the people of the chosen groups and of
// the admin group.
type memberSets struct {
	members, admins map[string]bool
}

// memberSets expands the groups on a server without the in-chain rule,
// each from the cache while it is fresh. Every person of the base is read
// only when a group must be read again.
func (r *reader) memberSets() (memberSets, error) {
	var users map[string]*goldap.Entry
	read := func(dn string) (map[string]bool, error) {
		if set, ok := r.cache.get(dn, r.now); ok {
			return set, nil
		}
		if users == nil {
			var err error
			if users, err = r.allUsers(); err != nil {
				return nil, err
			}
		}
		g, err := r.members(dn, users)
		if err != nil {
			return nil, err
		}
		set := make(map[string]bool, len(g.members))
		for k := range g.members {
			set[k] = true
		}
		if !g.incomplete {
			r.cache.put(dn, set, r.now)
		}
		return set, nil
	}
	out := memberSets{members: map[string]bool{}, admins: map[string]bool{}}
	for _, dn := range r.s.Groups {
		set, err := read(dn)
		if err != nil {
			return memberSets{}, err
		}
		for k := range set {
			out.members[k] = true
		}
	}
	if r.s.AdminGroup != "" {
		set, err := read(r.s.AdminGroup)
		if err != nil {
			return memberSets{}, err
		}
		for k := range set {
			out.admins[k] = true
		}
	}
	return out, nil
}

// domainBase is defaultNamingContext of the RootDSE.
func (r *reader) domainBase() (string, error) {
	res, err := r.c.Search(goldap.NewSearchRequest("", goldap.ScopeBaseObject, goldap.NeverDerefAliases,
		1, 10, false, "(objectClass=*)", []string{"defaultNamingContext"}, nil))
	if err != nil {
		return "", err
	}
	if len(res.Entries) != 1 {
		return "", errors.New("ldap: no RootDSE")
	}
	base := text(res.Entries[0], "defaultNamingContext")
	if base == "" || !validDN(base) {
		return "", errors.New("ldap: no defaultNamingContext")
	}
	return base, nil
}

// domainInfo is what the domain's root says about passwords.
type domainInfo struct {
	policy   addon.PasswordPolicy
	lockout  int
	hasRules bool
}

// domain reads minPwdLength, pwdProperties and lockoutThreshold from the
// domain's root (defaultNamingContext of the RootDSE). Only AD has them.
func (r *reader) domain() (domainInfo, error) {
	base, err := r.domainBase()
	if err != nil {
		return domainInfo{}, err
	}
	res, err := r.c.Search(goldap.NewSearchRequest(base, goldap.ScopeBaseObject, goldap.NeverDerefAliases,
		1, 10, false, "(objectClass=*)", []string{"minPwdLength", "pwdProperties", "lockoutThreshold"}, nil))
	if err != nil {
		return domainInfo{}, err
	}
	if len(res.Entries) != 1 {
		return domainInfo{}, errors.New("ldap: no domain root")
	}
	e := res.Entries[0]
	num := func(a string) (int, bool) {
		n, err := strconv.Atoi(strings.TrimSpace(e.GetEqualFoldAttributeValue(a)))
		return n, err == nil && n >= 0
	}
	var d domainInfo
	minLen, ok1 := num("minPwdLength")
	props, ok2 := num("pwdProperties")
	d.lockout, _ = num("lockoutThreshold")
	if ok1 && ok2 {
		d.hasRules = true
		// DOMAIN_PASSWORD_COMPLEX is bit 0x1 of pwdProperties.
		d.policy = addon.PasswordPolicy{MinLength: minLen, Complex: props&0x1 != 0}
	}
	return d, nil
}
