package ldap

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	goldap "github.com/go-ldap/ldap/v3"

	"github.com/quelquun667/orrby/internal/addon"
)

// verifyTimeout bounds one sign-in against the directory.
var verifyTimeout = 15 * time.Second

// minRefusal is the least time any answer but "ok" takes, from the start
// of VerifyPassword (owner's decision, 2026-11-26): an unknown name, which
// skips the person's bind, then answers no faster than a wrong password.
// A floor, never a bind of a made-up DN (that could lock a real account).
const minRefusal = 400 * time.Millisecond

// loginNameOK is the check of a name before it goes in a filter: valid
// UTF-8, 1 to 256 bytes, no control character nor NUL (plan v0.7 §2.1).
// It is escaped by ldap.EscapeFilter as well. Pure.
func loginNameOK(name string) bool {
	return name != "" && len(name) <= 256 && utf8.ValidString(name) && !hasControl(name) &&
		strings.TrimSpace(name) == name
}

// userFilter is the search of one person by name: the admin's filter and
// the escaped name. Pure.
func userFilter(s Settings, name string) string {
	return "(&" + s.UserFilter + "(" + s.UsernameAttr + "=" + goldap.EscapeFilter(name) + "))"
}

var unavailable = addon.VerifyResult{Status: addon.VerifyUnavailable}

// VerifyPassword checks a directory password: a search of the name as the
// service account (one result exactly), then a bind as that DN on a fresh
// connection. A wrong password and an unknown name give the same answer
// (VerifyWrong); a directory that does not answer gives VerifyUnavailable
// with ErrDirectoryUnavailable, which the core answers 503 without
// counting the attempt, and only while the password was not submitted to
// the directory: after the person's bind, a failure is VerifyWrong.
//
// Any answer but VerifyOK takes at least minRefusal.
func (a *Addon) VerifyPassword(ctx context.Context, req addon.VerifyRequest) (addon.VerifyResult, error) {
	start := a.clock()
	res, err := a.verifyOnce(ctx, req)
	if res.Status != addon.VerifyOK {
		if wait := minRefusal - a.clock().Sub(start); wait > 0 {
			a.pause(ctx, wait)
		}
	}
	return res, err
}

// verifyOnce is VerifyPassword without the floor.
func (a *Addon) verifyOnce(ctx context.Context, req addon.VerifyRequest) (addon.VerifyResult, error) {
	pw := req.Password.Reveal()
	// Before any call: an empty password, or one of spaces only, binds
	// anonymously on many servers (or once a proxy trims it), and a name
	// with a control character never reaches a filter.
	if strings.TrimSpace(pw) == "" || !loginNameOK(req.Username) {
		return addon.VerifyResult{Status: addon.VerifyWrong}, nil
	}
	h, s, err := a.running()
	if err != nil {
		return unavailable, fmt.Errorf("%w: %w", addon.ErrDirectoryUnavailable, err)
	}
	if !s.Configured() {
		return unavailable, fmt.Errorf("%w: no server set", addon.ErrDirectoryUnavailable)
	}
	select {
	case a.binds <- struct{}{}:
		defer func() { <-a.binds }()
	default:
		return addon.VerifyResult{Status: addon.VerifyBusy}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()
	svc, err := password(ctx, h, s)
	if err != nil {
		return unavailable, fmt.Errorf("%w: %w", addon.ErrDirectoryUnavailable, err)
	}
	c, done, err := serviceConn(ctx, s, svc)
	if err != nil {
		return unavailable, fmt.Errorf("%w: %w", addon.ErrDirectoryUnavailable, err)
	}
	defer done()
	r := &reader{c: c, s: s, now: h.Now(), cache: a.groups}
	res, err := c.Search(goldap.NewSearchRequest(s.UserBase, goldap.ScopeWholeSubtree, goldap.NeverDerefAliases,
		2, 10, false, userFilter(s, req.Username), r.userAttrs(), nil))
	if err != nil && !goldap.IsErrorWithCode(err, goldap.LDAPResultSizeLimitExceeded) {
		return unavailable, fmt.Errorf("%w: search: %w", addon.ErrDirectoryUnavailable, err)
	}
	if err != nil || len(res.Entries) != 1 {
		// Unknown or ambiguous: the same answer as a wrong password, after
		// a connection like the one a bind would take.
		if _, udone, err := dial(ctx, s); err == nil {
			udone()
		}
		return addon.VerifyResult{Status: addon.VerifyWrong}, nil
	}
	e := res.Entries[0]
	// A DN the directory gives empty, or that does not parse, would bind
	// anonymously on a server that does not follow RFC 4513: refused
	// before any bind.
	if !bindableDN(e.DN) {
		return addon.VerifyResult{Status: addon.VerifyWrong}, nil
	}
	// The person's bind, on a fresh connection: the service account's
	// stays the service account's.
	uc, udone, err := dial(ctx, s)
	if err != nil {
		return unavailable, fmt.Errorf("%w: %w", addon.ErrDirectoryUnavailable, err)
	}
	// From here the password was submitted to the directory: whatever
	// happens, the answer is never "unavailable" (contract of
	// addon.PasswordVerifier), so that a refused bind always counts.
	err = uc.Bind(e.DN, pw)
	udone()
	if err != nil {
		if goldap.IsErrorWithCode(err, goldap.LDAPResultInvalidCredentials) {
			return addon.VerifyResult{Status: bindStatus(err)}, nil
		}
		return addon.VerifyResult{Status: addon.VerifyWrong}, nil
	}
	u, ok := r.toUser(e)
	if !ok {
		return addon.VerifyResult{Status: addon.VerifyWrong}, nil
	}
	if u.Disabled {
		return addon.VerifyResult{Status: addon.VerifyLocked}, nil
	}
	member, admin, err := r.membership(e.DN)
	if err != nil || !member {
		// Outside the synced groups: refused like a wrong password, the
		// account has no place in Orrby.
		return addon.VerifyResult{Status: addon.VerifyWrong}, nil
	}
	return verified(u, admin, s.AdminGroup != ""), nil
}

// bindableDN reports whether the directory's DN of a person may be bound
// as: not empty, not only spaces, and a DN that parses. Pure.
func bindableDN(dn string) bool {
	if strings.TrimSpace(dn) == "" {
		return false
	}
	_, err := goldap.ParseDN(dn)
	return err == nil
}

// verified is the answer to a right password of an account enabled in the
// directory and in a synced group (decision 3 of #311: "ok" means active
// and member, with the stable id). The admin role is said only when an
// admin group is set (decision 4). Pure.
func verified(u addon.DirectoryUser, admin, adminGroupSet bool) addon.VerifyResult {
	if u.Disabled || u.ExternalID == "" {
		return addon.VerifyResult{Status: addon.VerifyWrong}
	}
	u.Admin = admin && adminGroupSet
	return addon.VerifyResult{Status: addon.VerifyOK, User: &u, Active: true, Member: true, AdminGroupSet: adminGroupSet}
}

// bindStatus reads Active Directory's reason in a refused bind ("data
// 775"): locked, expired, must change. Anything else is a wrong password.
// Pure.
func bindStatus(err error) addon.VerifyStatus {
	var le *goldap.Error
	if !errors.As(err, &le) || le.Err == nil {
		return addon.VerifyWrong
	}
	msg := le.Err.Error()
	switch {
	case strings.Contains(msg, "data 775"):
		return addon.VerifyLocked
	case strings.Contains(msg, "data 532"), strings.Contains(msg, "data 701"):
		return addon.VerifyExpired
	case strings.Contains(msg, "data 773"):
		return addon.VerifyMustChange
	case strings.Contains(msg, "data 533"):
		return addon.VerifyLocked
	}
	return addon.VerifyWrong
}
