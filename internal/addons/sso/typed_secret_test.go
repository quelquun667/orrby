package sso

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/sso/ssotest"
)

// "Test" takes the client secret typed and not saved yet, like the
// directory's typed password (owner's decision, 2026-12-03), and keeps it
// nowhere: not in the vault, not in the log, not in the answer.
func TestSSOTestTakesTheTypedSecret(t *testing.T) {
	ctx := context.Background()
	p := ssotest.New(t)
	a, h := started(t, p, nil)
	var log bytes.Buffer
	h.Log = &log
	if err := a.DeleteClientSecret(ctx); err != nil {
		t.Fatal(err)
	}
	const typed = "typed-Secr3t-not-saved"
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/test", strings.NewReader(body)))
		return rec
	}
	report := func(rec *httptest.ResponseRecorder) TestReport {
		t.Helper()
		var rep TestReport
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &rep) != nil {
			t.Fatalf("test %d %s", rec.Code, rec.Body)
		}
		return rep
	}

	// Nothing typed nor saved: "clientSecret", as before.
	if rep := report(post(`{}`)); rep.OK || len(rep.Problems) != 1 || rep.Problems[0] != ProblemNoSecret {
		t.Errorf("nothing typed nor saved: %+v", rep)
	}
	saved, _ := json.Marshal(a.settings)
	if err := a.Test(ctx, saved); !hasKey(err, ProblemNoSecret) {
		t.Errorf("Test without any secret: %v", err)
	} else if fe := (*addon.FieldError)(nil); !errors.As(err, &fe) || fe.Field != "clientSecret" {
		t.Errorf("Test without any secret, field: %v", err)
	}

	// The typed secret alone: the test passes.
	rec := post(`{"secret":"` + typed + `"}`)
	if rep := report(rec); !rep.OK || len(rep.Problems) != 0 {
		t.Errorf("typed secret: %+v", rep)
	}
	// With the sent settings too (the form always sends them).
	settings, _ := json.Marshal(map[string]any{"issuer": p.Issuer, "clientId": p.ClientID, "caCert": p.CA(),
		"allowedDomains": []string{"example.org"}})
	if rep := report(post(`{"settings":` + string(settings) + `,"secret":"` + typed + `"}`)); !rep.OK {
		t.Errorf("typed secret with the settings: %+v", rep)
	}

	// Kept nowhere.
	if strings.Contains(rec.Body.String(), typed) {
		t.Errorf("the answer carries the typed secret: %s", rec.Body)
	}
	if strings.Contains(log.String(), typed) {
		t.Errorf("the log carries the typed secret: %s", log.String())
	}
	if _, err := h.Secrets().Get(ctx, secretField); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("the typed secret was stored: %v", err)
	}
	if a.status().SecretSet || a.Issuer() != "" {
		t.Error("the typed secret counts as saved after the test")
	}
	if rep := report(post(`{}`)); rep.OK || rep.Problems[0] != ProblemNoSecret {
		t.Errorf("the next test without a typed secret: %+v", rep)
	}
	if p.Exchanges != 0 {
		t.Error("the test sent the typed secret to the provider")
	}
}

// A typed secret is checked as PUT /secret checks it.
func TestSSOTestRefusesABadTypedSecret(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	for name, secret := range map[string]string{
		"too long": strings.Repeat("s", maxSecretBytes+1),
		"control":  "s3cret\\u0007",
	} {
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/test",
			strings.NewReader(`{"secret":"`+secret+`"}`)))
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), keySecretBad) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	// The longest secret PUT /secret takes is taken here too.
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/test",
		strings.NewReader(`{"secret":"`+strings.Repeat("s", maxSecretBytes)+`"}`)))
	if rec.Code != http.StatusOK {
		t.Errorf("a secret of %d bytes: %d %s", maxSecretBytes, rec.Code, rec.Body)
	}
}

// A secret made of spaces only is no secret: the test and PUT /secret refuse
// it, as the directory refuses such a password, and the saved one stays.
func TestSSOSecretMadeOfSpacesIsRefused(t *testing.T) {
	ctx := context.Background()
	p := ssotest.New(t)
	a, h := started(t, p, nil)
	before, err := h.Secrets().Get(ctx, secretField)
	if err != nil || strings.TrimSpace(before.Reveal()) == "" {
		t.Fatalf("the saved secret: %v", err)
	}
	for name, secret := range map[string]string{
		"spaces":       "   ",
		"single space": " ",
		"no-break":     "  ",
		"ideographic":  "　",
	} {
		for _, route := range []struct{ method, path string }{{http.MethodPost, "/test"}, {http.MethodPut, "/secret"}} {
			rec := httptest.NewRecorder()
			a.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, route.method, route.path,
				strings.NewReader(`{"secret":"`+secret+`"}`)))
			if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), keySecretBad) {
				t.Errorf("%s %s %s: %d %s", route.method, route.path, name, rec.Code, rec.Body)
			}
		}
	}
	if after, err := h.Secrets().Get(ctx, secretField); err != nil || after.Reveal() != before.Reveal() {
		t.Errorf("the saved secret changed (%v)", err)
	}
}
