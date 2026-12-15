package directory

import (
	"container/list"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// OIDCExternalID is the external_id of an account the SSO created: the hex
// SHA-256 of issuer + "\n" + subject. The account is always found through
// user_identities; this only fills the column the users CHECK needs.
func OIDCExternalID(issuer, subject string) string {
	sum := sha256.Sum256([]byte(issuer + "\n" + subject))
	return hex.EncodeToString(sum[:])
}

// SafeReturn is where a sign-in sends the person back: path when it is a
// clean relative path of Orrby ("/…", neither "//" nor a backslash, no
// scheme nor host, no control character, at most 1024 bytes), "/"
// otherwise. No open redirect. Pure.
func SafeReturn(path string) string {
	if path == "" || len(path) > 1024 || path[0] != '/' || strings.HasPrefix(path, "//") ||
		strings.ContainsRune(path, '\\') || hasControl(path) {
		return "/"
	}
	// Decoded too: "/%2F%2Fevil" or "/%5Cevil" must not become one.
	dec, err := url.PathUnescape(path)
	if err != nil || strings.HasPrefix(dec, "//") || strings.ContainsRune(dec, '\\') || hasControl(dec) {
		return "/"
	}
	u, err := url.Parse(path)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return "/"
	}
	return path
}

// mfaMethods are the amr values that say the provider asked for a second
// factor (RFC 8176).
var mfaMethods = []string{"mfa", "otp", "hwk", "swk"}

// ProviderDidMFA reports whether Orrby may skip its own two-step sign-in
// for an SSO sign-in: only when the administrator chose to trust the
// provider's (off by default) and the token's amr says it asked for a
// second factor. Pure.
func ProviderDidMFA(trust bool, amr []string) bool {
	if !trust {
		return false
	}
	return slices.ContainsFunc(amr, func(m string) bool { return slices.Contains(mfaMethods, m) })
}

// SSODecision is what an SSO sign-in does.
type SSODecision int

// The decisions of an SSO sign-in.
const (
	// SSORefuse: answered like a failed sign-in, nothing created.
	SSORefuse SSODecision = iota
	// SSOSignIn: the linked account signs in.
	SSOSignIn
	// SSOCreate: a new account (source oidc, never an administrator).
	SSOCreate
	// SSOConflict: the name is taken: listed "To link", nothing created.
	SSOConflict
)

// reservedNames are names an account the SSO creates never takes, even
// when no account holds them: they read as Orrby's own or as a role
// (owner's decision, 2026-11-26).
var reservedNames = []string{
	"admin", "administrator", "root", "orrby", "system",
	"support", "security", "postmaster", "webmaster",
}

// PublicSSO is what GET /api/v1/auth/sso tells anyone, before any session:
// whether the sign-in page shows the SSO button, and its text ("" for the
// web app's default). Never the issuer nor the client id.
type PublicSSO struct {
	Enabled bool `json:"enabled"`
	// Label is the provider's name, never a whole sentence: the page composes
	// "Sign in with <Label>" in the person's language.
	Label string `json:"label"`
}

// PublicSSOOf is what the sign-in page is told about el, the added SSO addon
// (nil: none is added). The button shows only when a sign-in can succeed (a
// provider, its secret, and an access group or accepted domains; or the
// Entra ID addon ready for its issuer, entraOpen, whose sync is then the
// gate), and its text is told only then. entraOpen always comes from
// (*api.Server).entraGate().Open. Pure.
func PublicSSOOf(el addon.ExternalLogin, entraOpen bool) PublicSSO {
	if el == nil || el.Issuer() == "" {
		return PublicSSO{}
	}
	b, ok := el.(addon.SignInButton)
	open := ok && b.SignInOpen()
	if !open && !entraOpen {
		return PublicSSO{}
	}
	label := ""
	if ok {
		label = b.ButtonLabel()
	}
	return PublicSSO{Enabled: true, Label: label}
}

// ReservedName reports whether name, once normalized (NormalizeName), is
// one an account the SSO or the directory creates never takes. Pure.
func ReservedName(name string) bool {
	n, _ := NormalizeName(name)
	return slices.Contains(reservedNames, n)
}

// DecideSSO is the decision for a verified identity: linked is the account
// user_identities links it to (nil: none), nameTaken whether its name is
// an account already. A taken or reserved name is a conflict, listed "To
// link": it never creates the account nor merges it with another. It
// never links by email or name (owner's decision, 2026-11-26). Pure.
//
// gate is what the core knows of the Entra ID addon (owner's decision,
// 2026-12-15): EntraSSORefusal decides first (the token's issuer, tid and
// oid must be a linked Entra ID account's; a person of the tenant without a
// synced account is refused). An Entra ID account then signs in without
// the SSO's gate (Allowed) only while Entra ID is ready for this issuer
// (gate.Open): its sync is the gate. Otherwise the rules below.
func DecideSSO(id addon.Identity, linked *Account, nameTaken bool, gate EntraGate) SSODecision {
	if EntraSSORefusal(id, linked, gate) != "" {
		return SSORefuse
	}
	if linked != nil && linked.OfKind(KindEntra) && gate.Open {
		return SSOSignIn
	}
	switch {
	case !id.Allowed:
		return SSORefuse
	case linked != nil && linked.Disabled:
		return SSORefuse
	case linked != nil:
		return SSOSignIn
	}
	if _, ok := NormalizeName(id.Username); !ok {
		return SSORefuse
	}
	// A reserved name is a conflict whoever holds it: the caller writes it
	// without a local account (ReservedName first, owner's decision,
	// 2026-11-26).
	if ReservedName(id.Username) || nameTaken {
		return SSOConflict
	}
	return SSOCreate
}

// Pending is one SSO sign-in in flight, kept in memory by the core.
type Pending struct {
	State    string
	Nonce    string
	Verifier string
	Return   string
	// Issuer is the sso addon's issuer at the start: the identity must
	// come back from exactly this one.
	Issuer string
	// RedirectURL is the callback sent to the provider at the start, from
	// Orrby's address then: the end sends the same one, as the provider
	// asks, even if the address changed meanwhile (#95).
	RedirectURL string
	// LinkUser, when not 0, links the identity to this signed-in account
	// (the account page, DecideLink) instead of signing in. LinkSession is
	// SessionPrint of the session that started it, LinkStamp the
	// account's CredentialStamp then; such an entry lives LinkTTL.
	LinkUser    int64
	LinkSession string
	LinkStamp   string
	// LinkStart is when the link started: the provider's auth_time must
	// not be older (StaleLogin).
	LinkStart time.Time
	// Confirm makes the entry a confirmation of the session LinkSession
	// (DecideConfirm, #329) instead of a link: the identity must be the
	// one already linked to LinkUser, and nothing is linked. Return is
	// then the page of Orrby the browser comes back to.
	Confirm bool
	expires time.Time
}

// The bounds of the pending SSO sign-ins (owner's decision, 2026-11-26):
// PendingMax in all, PendingPerKey per address (an IPv6 one by its /64),
// PendingPerNet per network (an IPv6 one by its /48, an IPv4 one as it is;
// security review #329), each one PendingTTL.
const (
	PendingMax    = 10000
	PendingPerKey = 20
	PendingPerNet = 100
	PendingTTL    = 10 * time.Minute
)

// pendingEntry is a kept sign-in, with its address and network keys and
// its place in the order of arrival.
type pendingEntry struct {
	p    Pending
	key  string
	net  string
	elem *list.Element
}

// PendingStore keeps the SSO sign-ins in flight: each one 10 min and read
// once. It is bounded without ever refusing a new sign-in: past
// PendingPerKey for one address, or PendingPerNet for one network, the
// oldest of that address or network is dropped; past PendingMax in all,
// the oldest of all is dropped. So a flood from one address, or from every
// address of one IPv6 host (its /48, which one home line commonly holds),
// only ends its own sign-ins; ending the others' takes a flood from
// PendingMax/PendingPerNet networks (100 IPv4 addresses or IPv6 /48) at
// once, which is accepted. A new start always works (the starts are
// limited per address besides).
//
// Its memory is bounded by PendingMax entries, each with its keys and at
// most a 1 KiB return path (SafeReturn): about 15 MiB at most.
type PendingStore struct {
	mu    sync.Mutex
	m     map[string]*pendingEntry
	order *list.List // ids, oldest first
	byKey map[string][]string
	byNet map[string][]string
	now   func() time.Time
	// soonest is a lower bound of the earliest expiry (zero: none kept).
	soonest time.Time
}

// NewPendingStore returns an empty store; now is the clock (nil: time.Now).
func NewPendingStore(now func() time.Time) *PendingStore {
	if now == nil {
		now = time.Now
	}
	return &PendingStore{m: map[string]*pendingEntry{}, order: list.New(), byKey: map[string][]string{},
		byNet: map[string][]string{}, now: now}
}

// drop removes the entry id; s.mu is held.
func (s *PendingStore) drop(id string) {
	e, ok := s.m[id]
	if !ok {
		return
	}
	delete(s.m, id)
	s.order.Remove(e.elem)
	unindex(s.byKey, e.key, id)
	unindex(s.byNet, e.net, id)
}

// unindex removes id from the ids of key in index.
func unindex(index map[string][]string, key, id string) {
	ids := slices.DeleteFunc(index[key], func(x string) bool { return x == id })
	if len(ids) == 0 {
		delete(index, key)
	} else {
		index[key] = ids
	}
}

// RandomToken is 32 random bytes in base64url without padding.
func RandomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Put keeps p, started from the address key in the network net, under a
// new random id (the cookie's value). It drops the expired sign-ins, then
// the oldest of key past PendingPerKey, the oldest of net past
// PendingPerNet, then the oldest of all past PendingMax.
func (s *PendingStore) Put(key, net string, p Pending) (string, error) {
	id, err := RandomToken()
	if err != nil {
		return "", err
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	// A link lives LinkTTL and a sign-in PendingTTL, so the expiries do not
	// come in the order of arrival: once the earliest one has passed, every
	// entry is looked at (the table holds PendingMax at most) and the
	// earliest of those left is kept for the next time. The quota per
	// address is shared by links and sign-ins.
	if !now.Before(s.soonest) {
		s.soonest = time.Time{}
		for f := s.order.Front(); f != nil; {
			next := f.Next()
			old, _ := f.Value.(string)
			if exp := s.m[old].p.expires; !now.Before(exp) {
				s.drop(old)
			} else if s.soonest.IsZero() || exp.Before(s.soonest) {
				s.soonest = exp
			}
			f = next
		}
	}
	if ids := s.byKey[key]; len(ids) >= PendingPerKey {
		s.drop(ids[0])
	}
	if ids := s.byNet[net]; len(ids) >= PendingPerNet {
		s.drop(ids[0])
	}
	if len(s.m) >= PendingMax {
		old, _ := s.order.Front().Value.(string)
		s.drop(old)
	}
	ttl := PendingTTL
	if p.LinkUser != 0 {
		ttl = LinkTTL
	}
	p.expires = now.Add(ttl)
	if s.soonest.IsZero() || p.expires.Before(s.soonest) {
		s.soonest = p.expires
	}
	s.m[id] = &pendingEntry{p: p, key: key, net: net, elem: s.order.PushBack(id)}
	s.byKey[key] = append(s.byKey[key], id)
	s.byNet[net] = append(s.byNet[net], id)
	return id, nil
}

// Take returns the sign-in kept under id when state is its state (compared
// in constant time) and it has not expired. The entry is gone after the
// first Take, whatever the answer: a state is used once.
func (s *PendingStore) Take(id, state string) (Pending, bool) {
	s.mu.Lock()
	e, found := s.m[id]
	var p Pending
	if found {
		p = e.p
		s.drop(id)
	}
	s.mu.Unlock()
	if !found || state == "" || !s.now().Before(p.expires) {
		return Pending{}, false
	}
	if subtle.ConstantTimeCompare([]byte(p.State), []byte(state)) != 1 {
		return Pending{}, false
	}
	return p, true
}

// Len is the count of sign-ins in flight (tests).
func (s *PendingStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m)
}

// SameNonce compares the nonce the core kept with the token's, in constant
// time; an empty one never matches.
func SameNonce(kept, got string) bool {
	return kept != "" && subtle.ConstantTimeCompare([]byte(kept), []byte(got)) == 1
}
