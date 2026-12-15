// Package sso is the single sign-on addon (#305): people sign in to Orrby
// at an OpenID Connect provider (Entra ID, Keycloak, Authentik, Google...).
//
// It speaks OpenID Connect and decides nothing about accounts. The core
// owns the public routes /api/v1/auth/sso/start and /callback, draws and
// keeps the state, the nonce and the PKCE verifier (in memory, used once),
// checks the return path, the nonce and the issuer again, finds or creates
// the account by (issuer, subject) only, and opens the session. The addon
// does what needs the provider: discovery, the authorization address, the
// exchange of the code with the PKCE verifier, and the check of the ID
// token (signature with asymmetric algorithms only, exact issuer, audience,
// azp, expiry, nonce).
//
// It never makes anyone an administrator, and Orrby's groups never come
// from the provider: the access group only lets people in (plan v0.7 §1.7).
// The client secret is in the vault, never returned, and erased when the
// issuer changes.
package sso

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/quelquun667/orrby/internal/addon"
)

// ID is the single sign-on addon's id.
const ID = "sso"

// secretField holds the client secret, with the issuer it was given for.
const secretField = "client_secret"

// Addon is the single sign-on addon.
type Addon struct {
	mu        sync.Mutex
	host      addon.Host
	settings  Settings
	secretSet bool
	client    *http.Client
	found     *discovered
	// lastErr is the last refused or failed sign-in, for the status.
	lastErr *LastError

	// now is the clock; nil is time.Now.
	now func() time.Time
}

// New returns a single sign-on addon, not started.
func New() *Addon { return &Addon{} }

var (
	_ addon.Addon         = (*Addon)(nil)
	_ addon.Configurable  = (*Addon)(nil)
	_ addon.ExternalLogin = (*Addon)(nil)
	_ addon.Router        = (*Addon)(nil)
)

// Manifest describes the single sign-on addon: no table, no task.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_sso_name",
		DescriptionKey: "addon_sso_description",
		Version:        "0.1.0",
		// The directory layer: the core asks this addon's ExternalLogin
		// (addon.OpExternalLogin), and nothing else.
		Capabilities: []string{addon.CapDirectory},
		ForServer:    true,
	}
}

// Migrations: none, the addon has no table.
func (a *Addon) Migrations() fs.FS { return nil }

// Start keeps the host; the settings come with Apply, which the core calls
// right after.
func (a *Addon) Start(_ context.Context, h addon.Host) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host, a.settings, a.secretSet, a.client, a.found = h, Settings{}, false, nil, nil
	return nil
}

// Stop forgets the host: every sign-in then answers "unavailable".
func (a *Addon) Stop(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host, a.client, a.found = nil, nil, nil
	return nil
}

func (a *Addon) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// Validate checks settings without side effects.
func (a *Addon) Validate(_ context.Context, settings json.RawMessage) error {
	_, err := ParseSettings(settings)
	return err
}

// ValidateGated is addon.GateValidator: with a directory that syncs the
// tenant's people added (Entra ID), settings without an access group nor
// domains are taken; the SSO alone still lets nobody in by them (admit),
// the sync is the gate (owner's decision, 2026-12-15).
func (a *Addon) ValidateGated(_ context.Context, settings json.RawMessage, directoryGate bool) error {
	_, err := parseSettings(settings, strictness{caTime: true, gate: !directoryGate})
	return err
}

// NormalizeSettings is addon.SettingsNormalizer: the stored settings read
// into Settings (defaults applied), written back with every field, so that
// a field absent from older settings equals its default in the journal of a
// save. Unreadable settings come back unchanged.
func (a *Addon) NormalizeSettings(settings json.RawMessage) json.RawMessage {
	s, err := parseStored(settings)
	if err != nil {
		return settings
	}
	// A list that is empty is [] either way, not null.
	if s.AllowedDomains == nil {
		s.AllowedDomains = []string{}
	}
	out, err := json.Marshal(s)
	if err != nil {
		return settings
	}
	return out
}

// Apply switches to settings that passed Validate. When the issuer is not
// the one the client secret was given for, the secret is erased: it is
// never sent to another provider than the one it was typed for (plan v0.7
// §2.1).
func (a *Addon) Apply(ctx context.Context, settings json.RawMessage) error {
	s, err := parseStored(settings)
	if err != nil {
		return err
	}
	a.mu.Lock()
	h := a.host
	a.mu.Unlock()
	if h == nil {
		return addon.ErrStopped
	}
	var client *http.Client
	if s.Configured() {
		if client, err = newClient(s, a.clock); err != nil {
			return err
		}
	}
	_, err = clientSecret(ctx, h, s.Issuer, true)
	if err != nil && !errors.Is(err, errNoSecret) {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.settings, a.secretSet, a.client, a.found = s, err == nil, client, nil
	return nil
}

// errNoSecret: no client secret is stored for the issuer.
var errNoSecret = errors.New("sso: no client secret for this issuer")

// stored is the vault's value: the client secret and the issuer it was
// given for.
type stored struct {
	Issuer string `json:"issuer"`
	Secret string `json:"secret"`
}

// clientSecret returns the client secret stored for issuer. A secret given
// for another issuer is never returned, and erased with erase.
func clientSecret(ctx context.Context, h addon.Host, issuer string, erase bool) (string, error) {
	sec, err := h.Secrets().Get(ctx, secretField)
	if errors.Is(err, addon.ErrNotFound) {
		return "", errNoSecret
	}
	if err != nil {
		return "", err
	}
	var v stored
	if json.Unmarshal([]byte(sec.Reveal()), &v) != nil || v.Secret == "" || issuer == "" || v.Issuer != issuer {
		if !erase {
			return "", errNoSecret
		}
		if err := h.Secrets().Delete(ctx, secretField); err != nil {
			return "", fmt.Errorf("sso: erase the client secret: %w", err)
		}
		h.Logger().Warn("the SSO issuer changed: the client secret was erased")
		return "", errNoSecret
	}
	return v.Secret, nil
}

// SetClientSecret stores the client secret for the saved issuer.
func (a *Addon) SetClientSecret(ctx context.Context, secret string) error {
	a.mu.Lock()
	h, s := a.host, a.settings
	a.mu.Unlock()
	if h == nil {
		return addon.ErrStopped
	}
	if !s.Configured() {
		return errNotConfigured
	}
	b, err := json.Marshal(stored{Issuer: s.Issuer, Secret: secret}) //nolint:gosec // the vault's value, encrypted by the core
	if err != nil {
		return err
	}
	if err := h.Secrets().Put(ctx, secretField, addon.NewSecret(string(b))); err != nil {
		return err
	}
	a.mu.Lock()
	if a.settings.Issuer == s.Issuer {
		a.secretSet = true
	}
	a.mu.Unlock()
	return nil
}

// DeleteClientSecret erases the client secret.
func (a *Addon) DeleteClientSecret(ctx context.Context) error {
	a.mu.Lock()
	h := a.host
	a.mu.Unlock()
	if h == nil {
		return addon.ErrStopped
	}
	if err := h.Secrets().Delete(ctx, secretField); err != nil {
		return err
	}
	a.mu.Lock()
	a.secretSet = false
	a.mu.Unlock()
	return nil
}

var errNotConfigured = errors.New("sso: no provider is set")

// Issuer is the settings' issuer once the addon can sign people in (an
// issuer, a client id and a client secret), "" before: the core then
// refuses every sign-in.
func (a *Addon) Issuer() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.host == nil || !a.settings.Configured() || !a.secretSet {
		return ""
	}
	return a.settings.Issuer
}

// SignInOpen reports whether people can sign in (addon.SignInButton): a
// provider, its client secret, and an access group or accepted domains
// (closed by default, owner's decision, 2026-11-26).
func (a *Addon) SignInOpen() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.host != nil && a.settings.Configured() && a.secretSet && a.settings.Gated()
}

var _ addon.SignInButton = (*Addon)(nil)

// ButtonLabel is the sign-in button's text, "" for the web app's default.
func (a *Addon) ButtonLabel() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.settings.ButtonLabel
}

// LinkedNoPassword reports whether the accounts linked to the provider no
// longer sign in with a password (addon.LinkedPasswordPolicy, #325). A
// stopped addon says no.
func (a *Addon) LinkedNoPassword() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.host != nil && a.settings.LinkedNoPassword
}

var _ addon.LinkedPasswordPolicy = (*Addon)(nil)

// HasScope reports whether the running settings ask the provider for scope
// (addon.ScopeReporter): the Entra ID addon's test checks "profile", which
// brings the tid and oid claims. A stopped addon says no.
func (a *Addon) HasScope(scope string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.host != nil && slices.Contains(a.settings.Scopes, scope)
}

var _ addon.ScopeReporter = (*Addon)(nil)
var _ addon.SettingsNormalizer = (*Addon)(nil)
var _ addon.GateValidator = (*Addon)(nil)

// provider returns the running settings, their client and the discovered
// provider, discovering it again after discoveryTTL. Every failure is
// ErrDirectoryUnavailable.
func (a *Addon) provider(ctx context.Context) (addon.Host, Settings, *http.Client, *discovered, error) {
	a.mu.Lock()
	h, s, client, found := a.host, a.settings, a.client, a.found
	a.mu.Unlock()
	if h == nil || !s.Configured() || client == nil {
		return nil, Settings{}, nil, nil, unavailable(errNotConfigured)
	}
	now := a.clock()
	if found != nil && now.Sub(found.at) < discoveryTTL {
		return h, s, client, found, nil
	}
	found, err := discover(ctx, s, client, now)
	if err != nil {
		return nil, Settings{}, nil, nil, unavailable(err)
	}
	a.mu.Lock()
	if a.client == client {
		a.found = found
	}
	a.mu.Unlock()
	return h, s, client, found, nil
}

func (a *Addon) oauthConfig(s Settings, d *discovered, secret, redirect string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     s.ClientID,
		ClientSecret: secret,
		Endpoint:     d.p.Endpoint(),
		RedirectURL:  redirect,
		Scopes:       s.Scopes,
	}
}

// Begin returns the provider's authorization address for the state, the
// nonce and the S256 PKCE challenge the core drew.
func (a *Addon) Begin(ctx context.Context, ls addon.LoginStart) (string, error) {
	if ls.State == "" || ls.Nonce == "" || ls.Challenge == "" || ls.RedirectURL == "" {
		return "", errors.New("sso: incomplete sign-in start")
	}
	_, s, _, d, err := a.provider(ctx)
	if err != nil {
		a.noteRefusal(addon.SSORefusalOf(err))
		return "", err
	}
	opts := []oauth2.AuthCodeOption{
		oauth2.SetAuthURLParam("nonce", ls.Nonce),
		oauth2.SetAuthURLParam("code_challenge", ls.Challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	}
	if ls.ForceLogin {
		// A fresh sign-in at the provider (OIDC core §3.1.2.1); the core
		// checks auth_time on the way back where the token carries it.
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"), oauth2.SetAuthURLParam("max_age", "0"))
	}
	return a.oauthConfig(s, d, "", ls.RedirectURL).AuthCodeURL(ls.State, opts...), nil
}

// Finish exchanges the code with the PKCE verifier, then checks the ID
// token. A provider that does not answer is ErrDirectoryUnavailable; a
// refused code or token is any other error. A refusal is kept for the
// status (LastError).
func (a *Addon) Finish(ctx context.Context, f addon.LoginFinish) (addon.Identity, error) {
	id, err := a.finish(ctx, f)
	switch {
	case err != nil:
		a.noteRefusal(addon.SSORefusalOf(err))
	case !id.Allowed:
		a.noteRefusal(id.Refusal)
	}
	return id, err
}

// LastError is the last refused or failed sign-in: its reason (an
// addon.SSORefusal* code) and when.
type LastError struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

func (a *Addon) noteRefusal(reason string) {
	now := a.clock()
	a.mu.Lock()
	a.lastErr = &LastError{Reason: reason, At: now}
	a.mu.Unlock()
}

func (a *Addon) finish(ctx context.Context, f addon.LoginFinish) (addon.Identity, error) {
	if f.Code == "" || f.Verifier == "" || f.Nonce == "" || f.RedirectURL == "" {
		return addon.Identity{}, refused("incomplete callback")
	}
	h, s, client, d, err := a.provider(ctx)
	if err != nil {
		return addon.Identity{}, err
	}
	secret, err := clientSecret(ctx, h, s.Issuer, false)
	if err != nil {
		return addon.Identity{}, unavailable(err)
	}
	octx := context.WithValue(ctx, oauth2.HTTPClient, client)
	tok, err := a.oauthConfig(s, d, secret, f.RedirectURL).Exchange(octx, f.Code, oauth2.VerifierOption(f.Verifier))
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.Response != nil && re.Response.StatusCode < 500 {
			return addon.Identity{}, refused("the provider refused the code: %s", re.ErrorCode)
		}
		return addon.Identity{}, unavailable(err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return addon.Identity{}, refused("no ID token")
	}
	return a.verify(oidc.ClientContext(ctx, client), s, d, raw, f.Nonce)
}

// verify checks an ID token: go-oidc checks the signature with the
// provider's keys and an asymmetric algorithm only (signingAlgs), the
// issuer, the audience and the expiry; checkToken does the rest.
func (a *Addon) verify(ctx context.Context, s Settings, d *discovered, raw, nonce string) (addon.Identity, error) {
	now := a.clock()
	v := d.p.Verifier(&oidc.Config{
		ClientID:             s.ClientID,
		SupportedSigningAlgs: signingAlgs,
		Now:                  func() time.Time { return now.Add(-clockSkew) },
	})
	tok, err := v.Verify(ctx, raw)
	if err != nil {
		return addon.Identity{}, refused("ID token: %v", err)
	}
	var c claims
	var all map[string]any
	if err := tok.Claims(&c); err != nil {
		return addon.Identity{}, refusedFor(addon.SSORefusalClaimType, "claims: %v", err)
	}
	if err := tok.Claims(&all); err != nil {
		return addon.Identity{}, refusedFor(addon.SSORefusalClaimType, "claims: %v", err)
	}
	return checkToken(s, tok, c, all, nonce, now)
}
