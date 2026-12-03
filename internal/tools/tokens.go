package tools

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"regexp"
	"sync"
	"time"
)

// Orrby hands the Tools service one file at a time, by a URL on its internal
// listener: BlobPath followed by a token. The token is the only thing that
// opens the file, so it is:
//   - 256 random bits, kept by Orrby only as their SHA-256 (a memory dump or
//     a log shows no usable token);
//   - for one file at one version (Grant): the listener checks the file again
//     at each request and refuses it once the file changed;
//   - valid for TokenTTL and for many requests, since ffmpeg reads a file in
//     several Range requests (an MP4 whose index sits at the end);
//   - revoked as soon as the job that asked for it ends.

const (
	// BlobPath is the route of the internal listener; the token follows it.
	BlobPath = "/internal/tools/blob/"
	// TokenTTL is how long a token opens its file, at most.
	TokenTTL = 2 * time.Minute
	// maxTokens bounds the tokens alive at once: jobs run a few at a time
	// (the heavy-job slots), so reaching it means tokens are not revoked.
	maxTokens = 256
	// tokenBytes is 256 bits; tokenLen is their base64url length.
	tokenBytes = 32
	tokenLen   = 43
)

// ErrTooManyTokens is returned by Issue when maxTokens are alive.
var ErrTooManyTokens = errors.New("tools: too many job tokens alive")

// Grant is what a token opens: one file of a space at one version, or the
// built-in sample of the health check.
type Grant struct {
	// Node is the id of the file ("" for the sample).
	Node string
	// Version says which content of the file: Orrby compares it with the
	// file's current one at each request (object key, path, size, time).
	Version string
	// Size is the file's size at that version, checked again once the file
	// is opened.
	Size int64
	// Sample is the health check's sample video (Node and Version empty).
	Sample bool
}

type tokenEntry struct {
	grant   Grant
	expires time.Time
}

// Tokens holds the live tokens.
type Tokens struct {
	mu  sync.Mutex
	m   map[[sha256.Size]byte]tokenEntry
	now func() time.Time
}

// NewTokens returns an empty set; now is the clock (time.Now when nil).
func NewTokens(now func() time.Time) *Tokens {
	if now == nil {
		now = time.Now
	}
	return &Tokens{m: map[[sha256.Size]byte]tokenEntry{}, now: now}
}

// Issue returns a new token for g, valid TokenTTL, and the function that
// revokes it (safe to call more than once).
func (t *Tokens) Issue(g Grant) (token string, revoke func(), err error) {
	return t.IssueFor(g, TokenTTL)
}

// IssueFor is Issue with a token valid ttl: a conversion reads its file for
// as long as it runs (ConvertTokenTTL).
func (t *Tokens) IssueFor(g Grant, ttl time.Duration) (token string, revoke func(), err error) {
	var raw [tokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", nil, err
	}
	token = base64.RawURLEncoding.EncodeToString(raw[:])
	key := sha256.Sum256([]byte(token))
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	for k, e := range t.m {
		if !now.Before(e.expires) {
			delete(t.m, k)
		}
	}
	if len(t.m) >= maxTokens {
		return "", nil, ErrTooManyTokens
	}
	t.m[key] = tokenEntry{grant: g, expires: now.Add(ttl)}
	return token, func() {
		t.mu.Lock()
		delete(t.m, key)
		t.mu.Unlock()
	}, nil
}

// Lookup returns the grant of a live token: issued here, not revoked, not
// expired.
func (t *Tokens) Lookup(token string) (Grant, bool) {
	g, _, ok := t.Hold(token)
	return g, ok
}

// Hold is Lookup for a request that streams the file: live, called before
// each read, reports whether the token is still alive, so a request in
// progress stops once the job that asked for it ended (revoke) or the token
// expired, instead of streaming for as long as the connection allows.
func (t *Tokens) Hold(token string) (g Grant, live func() bool, ok bool) {
	if t == nil || len(token) != tokenLen {
		return Grant{}, nil, false
	}
	key := sha256.Sum256([]byte(token))
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.liveLocked(key)
	if !ok {
		return Grant{}, nil, false
	}
	return e.grant, func() bool {
		t.mu.Lock()
		defer t.mu.Unlock()
		_, ok := t.liveLocked(key)
		return ok
	}, true
}

// liveLocked returns the entry of key when it is alive, and forgets it once
// expired. t.mu is held.
func (t *Tokens) liveLocked(key [sha256.Size]byte) (tokenEntry, bool) {
	e, ok := t.m[key]
	if !ok {
		return tokenEntry{}, false
	}
	if !t.now().Before(e.expires) {
		delete(t.m, key)
		return tokenEntry{}, false
	}
	return e, true
}

// Len is the number of tokens held, expired ones included until the next
// Issue (tests).
func (t *Tokens) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.m)
}

// blobInText finds a blob URL's token in a text (a path, a log line, what
// ffmpeg wrote on stderr).
var blobInText = regexp.MustCompile(regexp.QuoteMeta(BlobPath) + `[A-Za-z0-9_-]*`)

// Redact replaces every token of a blob URL in s, so that what is logged
// never holds one.
func Redact(s string) string {
	return blobInText.ReplaceAllLiteralString(s, BlobPath+"[redacted]")
}
