package tools

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The API of the Tools container answers only Orrby: the host routes to the
// internal network, so any local account could otherwise take its job slot
// (security review of 2026-11-18).

func TestWriteSecretMakesANewReadableSecret(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "secret")
	a, err := WriteSecret(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := WriteSecret(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) < minSecretLen || a == b {
		t.Fatalf("secrets %q then %q", a, b)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o644 {
		t.Errorf("mode %v: the Tools container's user must read it", st.Mode().Perm())
	}
	got, _ := os.ReadFile(p) //nolint:gosec // a test file
	if strings.TrimSpace(string(got)) != b {
		t.Errorf("file holds %q, want the last secret", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("%d files in the folder, want the secret only", len(entries))
	}
}

// secretServer is a Tools server that asks for the secret in a file of its
// own; ran is created when ffprobe runs.
func secretServer(t *testing.T) (url, secretFile, ran string) {
	t.Helper()
	dir := t.TempDir()
	secretFile = filepath.Join(dir, "secret")
	ran = filepath.Join(dir, "ran")
	probe := script(t, "ffprobe", `touch `+ran+`
cat <<'EOF'
`+probeJSON+`
EOF`)
	ts := newServer(t, "unused", probe, func(c *Config) { c.SecretFile = secretFile })
	return ts.URL, secretFile, ran
}

func postWith(t *testing.T, url, auth string) (int, string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/v1/probe", strings.NewReader(`{"url":"`+okURL+`"}`))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestJobsNeedTheSharedSecret(t *testing.T) {
	url, secretFile, ran := secretServer(t)
	check := func(label, auth string, wantStatus int, wantCode string) {
		t.Helper()
		status, body := postWith(t, url, auth)
		if status != wantStatus || (wantCode != "" && errCode(t, []byte(body)) != wantCode) {
			t.Errorf("%s: status %d body %s, want %d %s", label, status, body, wantStatus, wantCode)
		}
		if _, err := os.Stat(ran); (err == nil) != (wantStatus == http.StatusOK) {
			t.Errorf("%s: ffprobe ran: %v", label, err == nil)
		}
		_ = os.Remove(ran)
	}
	// No file yet: the Tools container refuses everything, and says why.
	check("no secret file", "Bearer "+strings.Repeat("a", minSecretLen), http.StatusUnauthorized, "no_secret")
	secret, err := WriteSecret(secretFile)
	if err != nil {
		t.Fatal(err)
	}
	check("no secret sent", "", http.StatusUnauthorized, "unauthorized")
	check("another secret", "Bearer "+strings.Repeat("a", len(secret)), http.StatusUnauthorized, "unauthorized")
	check("the secret as a password", "Basic "+secret, http.StatusUnauthorized, "unauthorized")
	check("the secret", "Bearer "+secret, http.StatusOK, "")
	// Orrby restarted: a new secret; the old one is refused.
	if _, err := WriteSecret(secretFile); err != nil {
		t.Fatal(err)
	}
	check("the secret of an earlier start", "Bearer "+secret, http.StatusUnauthorized, "unauthorized")
	// A file too short to be a secret is no secret.
	if err := os.WriteFile(secretFile, []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("a short file", "Bearer short", http.StatusUnauthorized, "no_secret")
}

// Orrby's client sends the secret with every job, and a refusal reaches it
// as a 401 with the code that says why.
func TestClientSendsTheSharedSecret(t *testing.T) {
	url, secretFile, _ := secretServer(t)
	secret, err := WriteSecret(secretFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		secret string
		want   int
	}{{secret, http.StatusOK}, {"", http.StatusUnauthorized}, {strings.Repeat("b", len(secret)), http.StatusUnauthorized}} {
		c, err := NewClient(ClientConfig{ServiceURL: url, BlobBase: "http://" + allowedHost, Secret: tc.secret})
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Probe(t.Context(), Grant{Sample: true})
		var te *Error
		switch {
		case tc.want == http.StatusOK && err != nil:
			t.Errorf("with the secret: %v", err)
		case tc.want != http.StatusOK && (!errors.As(err, &te) || te.Status != tc.want || te.Code != "unauthorized"):
			t.Errorf("secret %q: %v, want 401 unauthorized", tc.secret, err)
		}
	}
}
