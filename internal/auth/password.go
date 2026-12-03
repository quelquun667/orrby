// Package auth holds the authentication building blocks: password hashing,
// session tokens, credential rules and the attempt rate limiter. Nothing here
// depends on HTTP or on the database.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

// Params are the argon2id cost parameters.
type Params struct {
	Memory  uint32 // KiB
	Time    uint32 // passes
	Threads uint8
}

// DefaultParams is the OWASP minimum for argon2id: 19 MiB, 2 passes, 1 lane.
var DefaultParams = Params{Memory: 19 * 1024, Time: 2, Threads: 1}

const (
	saltLen = 16
	keyLen  = 32

	// Bounds accepted when reading a stored hash, so a corrupt or planted row
	// cannot make one login cost much more than a normal one.
	maxMemory  = 256 << 10 // 256 MiB, in KiB
	maxTime    = 10
	maxThreads = 4
)

// ErrMalformedHash is returned for a stored hash that is not an argon2id PHC
// string this package can verify.
var ErrMalformedHash = errors.New("auth: malformed password hash")

var b64 = base64.RawStdEncoding

// hashSlots caps how many hashes run at once: each one holds Params.Memory,
// and a burst of logins must not exhaust the server's memory.
var hashSlots = make(chan struct{}, max(2, runtime.NumCPU()))

// slotWait is how long a hash waits for a free slot before giving up.
var slotWait = 10 * time.Second

// ErrBusy is returned when no hash slot freed up within 10 seconds, or the
// context ended while waiting. The client should retry a bit later.
var ErrBusy = errors.New("auth: too many password hashes at once")

func derive(ctx context.Context, password string, salt []byte, p Params, n uint32) ([]byte, error) {
	// Checked first: a select with a free slot would otherwise pick at random.
	if ctx.Err() != nil {
		return nil, ErrBusy
	}
	timer := time.NewTimer(slotWait)
	defer timer.Stop()
	select {
	case hashSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ErrBusy
	case <-timer.C:
		return nil, ErrBusy
	}
	defer func() { <-hashSlots }()
	return argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, n), nil
}

// HashPassword hashes password with argon2id and a random 16-byte salt, and
// returns it as a PHC string:
// $argon2id$v=19$m=19456,t=2,p=1$<salt>$<key> (unpadded standard base64).
// It returns ErrBusy when it cannot get a hash slot (see derive).
func HashPassword(ctx context.Context, password string, p Params) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: read salt: %w", err)
	}
	key, err := derive(ctx, password, salt, p, keyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("$argon2id$v=%d$%s$%s$%s", argon2.Version, formatParams(p),
		b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// VerifyPassword reports whether password matches the PHC hash. The keys are
// compared in constant time. It returns ErrBusy when it cannot get a hash
// slot within 10 seconds or before ctx ends.
func VerifyPassword(ctx context.Context, password, hash string) (bool, error) {
	p, salt, key, err := parsePHC(hash)
	if err != nil {
		return false, err
	}
	got, err := derive(ctx, password, salt, p, uint32(len(key))) //nolint:gosec // len(key) <= 64, checked by parsePHC
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, key) == 1, nil
}

func formatParams(p Params) string {
	return fmt.Sprintf("m=%d,t=%d,p=%d", p.Memory, p.Time, p.Threads)
}

func parsePHC(s string) (Params, []byte, []byte, error) {
	parts := strings.Split(s, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" ||
		parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return Params{}, nil, nil, ErrMalformedHash
	}
	var p Params
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.Memory, &p.Time, &p.Threads); err != nil ||
		formatParams(p) != parts[3] ||
		p.Threads == 0 || p.Threads > maxThreads || p.Time == 0 || p.Time > maxTime ||
		p.Memory < 8*uint32(p.Threads) || p.Memory > maxMemory {
		return Params{}, nil, nil, ErrMalformedHash
	}
	salt, err := b64.DecodeString(parts[4])
	if err != nil || len(salt) < 8 {
		return Params{}, nil, nil, ErrMalformedHash
	}
	key, err := b64.DecodeString(parts[5])
	if err != nil || len(key) < 16 || len(key) > 64 {
		return Params{}, nil, nil, ErrMalformedHash
	}
	return p, salt, key, nil
}
