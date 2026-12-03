package tools

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// The API of the Tools container answers only Orrby: Docker routes the host
// to an internal network, so any account of the host could otherwise reach
// its port and take its job slot. Orrby writes a new random secret at every
// start into a volume that both containers mount (tools-secret: read-write
// in Orrby, read-only in Tools); the Tools server reads it at each request
// and compares it, in constant time, with the one the request carries.

// DefaultSecretFile is where both containers of deploy/docker-compose.yml
// find the secret (the tools-secret volume).
const DefaultSecretFile = "/tools-secret/secret"

// minSecretLen is the shortest secret accepted: 32 random bytes in base64
// make 43 characters.
const minSecretLen = 43

var (
	// errNoSecret: the Tools server has no secret to compare with, so it
	// refuses every job.
	errNoSecret = &apiError{http.StatusUnauthorized, "no_secret",
		"the Tools container has no shared secret: both containers must mount the tools-secret volume (docs/upgrade.md)"}
	// errBadSecret: the request carries no secret or another one.
	errBadSecret = &apiError{http.StatusUnauthorized, "unauthorized",
		"Orrby's shared secret is missing or does not match: both containers must mount the same tools-secret volume (docs/upgrade.md)"}
)

// WriteSecret writes a new random secret to path, readable by the Tools
// container's user (0644, the folder is the volume's), and returns it. The
// file is replaced in one rename: the Tools server never reads half of it.
func WriteSecret(path string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	secret := base64.RawURLEncoding.EncodeToString(b)
	tmp, err := os.CreateTemp(filepath.Dir(path), ".secret-*")
	if err != nil {
		return "", fmt.Errorf("tools: shared secret: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.WriteString(secret + "\n"); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("tools: shared secret: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil { //nolint:gosec // G302: the Tools container's user must read it; nothing else runs in either container
		_ = tmp.Close()
		return "", fmt.Errorf("tools: shared secret: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("tools: shared secret: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("tools: shared secret: %w", err)
	}
	return secret, nil
}

// checkSecret compares the secret of r (Authorization: Bearer) with the one
// in s.cfg.SecretFile, read now: Orrby writes a new one at each start.
func (s *Server) checkSecret(r *http.Request) error {
	b, err := os.ReadFile(s.cfg.SecretFile)
	want := strings.TrimSpace(string(b))
	if err != nil || len(want) < minSecretLen {
		return errNoSecret
	}
	scheme, got, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return errBadSecret
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(want)) != 1 {
		return errBadSecret
	}
	return nil
}
