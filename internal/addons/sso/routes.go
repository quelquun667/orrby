package sso

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// The routes of the single sign-on addon, under /api/v1/addons/sso/, for
// administrators only (the core checks the Origin of every change):
//
//	GET    /status                -> 200 Status
//	PUT    /secret  {secret}      -> 204: the client secret, for the saved issuer
//	DELETE /secret                -> 204
//	POST   /test    {settings?, secret?} -> 200 TestReport
//
// The secret is never returned: Status only says whether it is set. A
// secret sent to /test is only checked for that test: it is never stored,
// logged nor sent back (owner's decision, 2026-12-03, like the directory's
// typed password).

// Handler serves the routes.
func (a *Addon) Handler() http.Handler { return http.HandlerFunc(a.serve) }

const (
	maxBody         = 128 << 10
	maxSecretBytes  = 1024
	keySecretBad    = "addon_sso_secret_invalid"
	keyNeedsIssuer  = "addon_sso_not_configured"
	keyAddonStopped = "addon_in_error"
)

// Status is what GET /api/v1/addons/sso/status says (SsoStatus in
// web/src/lib/api/types.ts).
type Status struct {
	// Configured: an issuer and a client id are saved.
	Configured bool `json:"configured"`
	// SecretSet: a client secret is stored for the saved issuer.
	SecretSet bool `json:"secretSet"`
	// Ready: people can sign in (configured, with a secret).
	Ready bool `json:"ready"`
	// Open: a provider is set without an access group nor accepted
	// domains: nobody can sign in until one is set.
	Open bool `json:"open"`
	// CAExpired: the CA certificate of the settings is out of its dates;
	// sign-ins fail (provider_unreachable) until a new one is saved.
	CAExpired bool `json:"caExpired"`
	// LastError is the last refused or failed sign-in, null before.
	LastError *LastError `json:"lastError"`
}

// TestReport is what "Test" found (SsoTestReport in types.ts): OK, or the
// problems in plain words, as message keys, in the order to fix them.
type TestReport struct {
	OK       bool     `json:"ok"`
	Problems []string `json:"problems"`
	// Warnings are doubts that leave OK true, as message keys.
	Warnings []string `json:"warnings"`
	// Certificate is the certificate the provider presented when Orrby
	// does not trust it, for the admin to import the right CA.
	Certificate *CertInfo `json:"certificate"`
	// Endpoints are the provider's addresses found by discovery.
	Endpoints *Endpoints `json:"endpoints"`
}

// Endpoints are the provider's addresses, as discovery gave them.
type Endpoints struct {
	Authorization string `json:"authorization"`
	Token         string `json:"token"`
	Keys          string `json:"keys"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func (a *Addon) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	h := a.host
	a.mu.Unlock()
	if h == nil {
		writeError(w, http.StatusServiceUnavailable, keyAddonStopped, "the single sign-on addon is stopped")
		return
	}
	who, ok := h.Caller(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "sign in first")
		return
	}
	if !who.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "administrators only")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	switch {
	case r.URL.Path == "/status" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, a.status())
	case r.URL.Path == "/secret" && r.Method == http.MethodPut:
		var body struct {
			Secret string `json:"secret"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
			return
		}
		if !validSecret(body.Secret) {
			writeError(w, http.StatusUnprocessableEntity, keySecretBad, "enter the client secret")
			return
		}
		switch err := a.SetClientSecret(r.Context(), body.Secret); {
		case errors.Is(err, errNotConfigured):
			writeError(w, http.StatusConflict, keyNeedsIssuer, "save the issuer and the client id first")
		case err != nil:
			writeError(w, http.StatusInternalServerError, "internal", "the secret could not be stored")
		default:
			h.Logger().Info("SSO client secret set", "actor", who.Username)
			w.WriteHeader(http.StatusNoContent)
		}
	case r.URL.Path == "/secret" && r.Method == http.MethodDelete:
		if err := a.DeleteClientSecret(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "the secret could not be erased")
			return
		}
		h.Logger().Info("SSO client secret erased", "actor", who.Username)
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/test" && r.Method == http.MethodPost:
		var body struct {
			Settings json.RawMessage `json:"settings"`
			// Secret is the client secret typed and not saved yet: the
			// test takes it instead of the stored one, and keeps nothing.
			Secret string `json:"secret"`
		}
		if r.ContentLength != 0 && json.NewDecoder(r.Body).Decode(&body) != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
			return
		}
		if body.Secret != "" && !validSecret(body.Secret) {
			writeError(w, http.StatusUnprocessableEntity, keySecretBad, "enter the client secret")
			return
		}
		s, err := a.testSettings(body.Settings)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "addon_settings_invalid", "the settings are not valid")
			return
		}
		writeJSON(w, http.StatusOK, a.probeWith(r.Context(), h, s, body.Secret))
	default:
		writeError(w, http.StatusNotFound, "not_found", "not found")
	}
}

func (a *Addon) status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := Status{Configured: a.settings.Configured(), SecretSet: a.secretSet, LastError: a.lastErr}
	st.Ready = st.Configured && st.SecretSet
	st.Open = st.Configured && !a.settings.Gated()
	if a.settings.CACert != "" {
		_, err := ParseCA(a.settings.CACert, a.clock())
		st.CAExpired = err != nil
	}
	return st
}

// testSettings are the sent settings, or the saved ones without.
func (a *Addon) testSettings(raw json.RawMessage) (Settings, error) {
	if len(raw) == 0 || string(raw) == "null" {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.settings, nil
	}
	return parseSettings(raw, strictness{caTime: true})
}

// Test tries the settings for real: discovery, keys, algorithms, PKCE and
// the client secret. It returns the first problem as a *addon.FieldError
// on "issuer" ("clientSecret" for a missing secret, "accessGroup" for
// settings without an access group nor accepted domains).
func (a *Addon) Test(ctx context.Context, settings json.RawMessage) error {
	s, err := parseSettings(settings, strictness{caTime: true})
	if err != nil {
		return err
	}
	a.mu.Lock()
	h := a.host
	a.mu.Unlock()
	if h == nil {
		return addon.ErrStopped
	}
	rep := a.probe(ctx, h, s)
	if rep.OK {
		return nil
	}
	field := "issuer"
	switch rep.Problems[0] {
	case ProblemNoSecret:
		field = "clientSecret"
	case ProblemOpen:
		field = "accessGroup"
	}
	return &addon.FieldError{Field: field, Key: rep.Problems[0]}
}

// validSecret says whether a client secret can be stored or tested: not
// empty nor made of spaces only (the directory refuses such a password too),
// at most maxSecretBytes of UTF-8 text without control characters.
func validSecret(secret string) bool {
	return strings.TrimSpace(secret) != "" && len(secret) <= maxSecretBytes && utf8.ValidString(secret) && !hasControl(secret)
}

// probe runs the discovery of s and says in plain words what is missing,
// with the stored client secret. It keeps nothing.
func (a *Addon) probe(ctx context.Context, h addon.Host, s Settings) TestReport {
	return a.probeWith(ctx, h, s, "")
}

// probeWith is probe with a typed client secret: when typed is not empty
// the test takes it instead of the stored one (a secret typed but not saved
// yet). The typed secret is only looked at: never stored, logged nor
// returned.
func (a *Addon) probeWith(ctx context.Context, h addon.Host, s Settings, typed string) TestReport {
	rep := TestReport{Problems: []string{}, Warnings: warningsOf(s)}
	if !s.Configured() {
		rep.Problems = append(rep.Problems, ProblemNotConfigured)
		return rep
	}
	// The rule first, in plain words: without an access group nor accepted
	// domains nobody can sign in (the settings cannot be saved so).
	if !s.Gated() {
		rep.Problems = append(rep.Problems, ProblemOpen)
	}
	now := a.clock()
	if s.CACert != "" {
		if _, err := ParseCA(s.CACert, now); err != nil {
			rep.Problems = append(rep.Problems, ProblemCertificate)
			return rep
		}
	}
	client, err := newClient(s, a.clock)
	if err != nil {
		rep.Problems = append(rep.Problems, ProblemCertificate)
		return rep
	}
	d, err := discover(ctx, s, client, now)
	if err != nil {
		var de *discoveryError
		if errors.As(err, &de) {
			rep.Problems = append(rep.Problems, de.Problem)
			rep.Certificate = de.Cert
		} else {
			rep.Problems = append(rep.Problems, ProblemDiscovery)
		}
		return rep
	}
	rep.Endpoints = &Endpoints{Authorization: d.meta.AuthURL, Token: d.meta.TokenURL, Keys: d.meta.JWKSURL}
	if len(d.meta.PKCE) > 0 && !slices.Contains(d.meta.PKCE, "S256") {
		rep.Problems = append(rep.Problems, ProblemNoS256)
	}
	if err := fetchKeys(ctx, client, d.meta.JWKSURL); err != nil {
		rep.Problems = append(rep.Problems, ProblemKeys)
	}
	// A typed secret stands for the stored one; without it, the stored one.
	if typed == "" {
		if _, err := clientSecret(ctx, h, s.Issuer, false); err != nil {
			rep.Problems = append(rep.Problems, ProblemNoSecret)
		}
	}
	rep.OK = len(rep.Problems) == 0
	return rep
}

// fetchKeys checks that the provider's key set answers with at least one
// key.
func fetchKeys(ctx context.Context, client *http.Client, jwksURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if resp.StatusCode != http.StatusOK {
		return errors.New("sso: the key set did not answer 200")
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&set); err != nil {
		return err
	}
	if len(set.Keys) == 0 {
		return errors.New("sso: the key set is empty")
	}
	return nil
}
