package auth

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestHashPasswordRoundTrip(t *testing.T) {
	hash, err := HashPassword(t.Context(), "correct horse battery", DefaultParams)
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Errorf("hash = %q, want the argon2id PHC prefix with the OWASP parameters", hash)
	}
	p, salt, key, err := parsePHC(hash)
	if err != nil || p != DefaultParams || len(salt) != 16 || len(key) != 32 {
		t.Fatalf("parsePHC() = %+v, %d-byte salt, %d-byte key, %v", p, len(salt), len(key), err)
	}

	if ok, err := VerifyPassword(t.Context(), "correct horse battery", hash); err != nil || !ok {
		t.Errorf("VerifyPassword(right) = %v, %v; want true", ok, err)
	}
	if ok, err := VerifyPassword(t.Context(), "correct horse batterY", hash); err != nil || ok {
		t.Errorf("VerifyPassword(wrong) = %v, %v; want false", ok, err)
	}

	other, err := HashPassword(t.Context(), "correct horse battery", DefaultParams)
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	if other == hash {
		t.Error("two hashes of the same password are equal: the salt is not random")
	}
}

func TestVerifyPasswordMalformed(t *testing.T) {
	good, err := HashPassword(t.Context(), "whatever-password", Params{Memory: 64, Time: 1, Threads: 1})
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	parts := strings.Split(good, "$")
	for _, hash := range []string{
		"",
		"plain",
		strings.Replace(good, "argon2id", "argon2i", 1),
		strings.Replace(good, "v=19", "v=16", 1),
		strings.Replace(good, "m=64,", "m=64 ,", 1),
		strings.Replace(good, "m=64,", "m=9999999999,", 1),
		strings.Replace(good, "t=1", "t=0", 1),
		strings.Replace(good, "t=1", "t=100", 1),
		strings.Replace(good, "p=1", "p=0", 1),
		strings.Replace(good, "m=64,", "m=262145,", 1), // over 256 MiB
		strings.Replace(good, "t=1", "t=11", 1),
		strings.Replace(good, "p=1", "p=5", 1),
		"$" + strings.Join(parts[1:4], "$") + "$!!$" + parts[5],
		"$" + strings.Join(parts[1:5], "$") + "$c2hvcnQ",
		good + "$extra",
	} {
		if ok, err := VerifyPassword(t.Context(), "whatever-password", hash); err == nil || ok {
			t.Errorf("VerifyPassword(%q) = %v, %v; want ErrMalformedHash", hash, ok, err)
		}
	}
}

func TestParsePHCBounds(t *testing.T) {
	good, err := HashPassword(t.Context(), "whatever-password", Params{Memory: 64, Time: 1, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	// The largest accepted parameters still parse (they are not hashed here).
	at := strings.Replace(good, "m=64,t=1,p=1", "m=262144,t=10,p=4", 1)
	if p, _, _, err := parsePHC(at); err != nil || p != (Params{Memory: 262144, Time: 10, Threads: 4}) {
		t.Errorf("parsePHC(at the bounds) = %+v, %v", p, err)
	}
}

func TestSessionToken(t *testing.T) {
	token, hash, err := NewSessionToken()
	if err != nil {
		t.Fatalf("NewSessionToken() error = %v", err)
	}
	if len(token) != 43 { // 32 bytes in unpadded base64url
		t.Errorf("token length = %d, want 43", len(token))
	}
	if !bytes.Equal(hash, HashSessionToken(token)) || len(hash) != 32 {
		t.Error("hash is not the SHA-256 of the token")
	}
	other, _, _ := NewSessionToken()
	if other == token {
		t.Error("two tokens are equal")
	}
}

func TestValidateUsername(t *testing.T) {
	tests := map[string]string{
		"":                                  FieldRequired,
		"ab":                                FieldTooShort,
		"A":                                 FieldTooShort,
		"abc":                               "",
		"alex":                              "",
		"a.b_c-9":                           "",
		strings.Repeat("a", 32):             "",
		strings.Repeat("a", 33):             FieldTooLong,
		strings.Repeat("A", 40):             FieldTooLong,
		"Alex":                              FieldInvalid,
		"9lives":                            FieldInvalid,
		".alex":                             FieldInvalid,
		"al ex":                             FieldInvalid,
		"alex/..":                           FieldInvalid,
		"élodie":                            FieldInvalid,
		"éé":                                FieldTooShort, // 2 code points, 4 bytes
		"a" + strings.Repeat("é", 31):       FieldInvalid,  // 32 code points, valid length
		"a" + strings.Repeat("é", 32) + "b": FieldTooLong,
	}
	for in, want := range tests {
		if got := ValidateUsername(in); got != want {
			t.Errorf("ValidateUsername(%q) = %q, want %q", in, got, want)
		}
	}
}

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func newTestLimiter(max int, window time.Duration, maxKeys int) (*Limiter, *fakeClock) {
	clock := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	l := NewLimiter(max, window, maxKeys)
	l.now = clock.now
	return l, clock
}

func TestLimiterWindow(t *testing.T) {
	l, clock := newTestLimiter(5, 15*time.Minute, 100)
	for i := range 5 {
		if ok, _ := l.Hit("k"); !ok {
			t.Fatalf("attempt %d refused, want allowed", i+1)
		}
		clock.t = clock.t.Add(time.Minute)
	}
	ok, retry := l.Hit("k")
	if ok || retry != 10*time.Minute {
		t.Fatalf("6th attempt = %v, %v; want refused for 10m", ok, retry)
	}
	if ok, _ := l.Hit("other"); !ok {
		t.Error("another key is refused")
	}

	clock.t = clock.t.Add(10*time.Minute - time.Second)
	if ok, retry := l.Hit("k"); ok || retry != time.Second {
		t.Errorf("1s before the window ends = %v, %v; want refused for 1s", ok, retry)
	}
	clock.t = clock.t.Add(time.Second)
	if ok, _ := l.Hit("k"); !ok {
		t.Error("attempt after the window refused")
	}
}

func TestLimiterUndoAndReset(t *testing.T) {
	l, _ := newTestLimiter(2, time.Minute, 100)
	l.Hit("k")
	second, _, _ := l.Take("k")
	if ok, _ := l.Hit("k"); ok {
		t.Fatal("3rd attempt allowed")
	}
	second.Undo()
	if ok, _ := l.Hit("k"); !ok {
		t.Error("attempt after Undo refused")
	}
	l.Reset("k")
	if l.Len() != 0 {
		t.Errorf("Len() after Reset = %d, want 0", l.Len())
	}
	j, _, _ := l.Take("j")
	j.Undo()
	var missing *Attempt // what Take returns when it refuses
	missing.Undo()
	if l.Len() != 0 {
		t.Errorf("Len() after undoing the only attempt = %d, want 0", l.Len())
	}
}

func TestLimiterBounded(t *testing.T) {
	l, clock := newTestLimiter(1, time.Minute, 3)
	for _, k := range []string{"a", "b", "c"} {
		l.Hit(k)
		clock.t = clock.t.Add(time.Second)
	}
	// Full and nothing expired: no running window is forgotten, "d" is
	// counted in the shared overflow window (issue #73).
	l.Hit("d")
	if l.Len() != 3 {
		t.Fatalf("Len() = %d, want 3", l.Len())
	}
	if ok, _ := l.Hit("b"); ok {
		t.Error("b was evicted")
	}
	if ok, _ := l.Hit("a"); ok {
		t.Error("a was evicted while its window runs")
	}

	// Expired windows are dropped first.
	clock.t = clock.t.Add(2 * time.Minute)
	for i := range 1000 {
		l.Hit(string(rune('A' + i%50)))
	}
	if l.Len() > 3 {
		t.Errorf("Len() = %d, want at most 3", l.Len())
	}
}

func TestRetryAfterSeconds(t *testing.T) {
	tests := map[time.Duration]int{
		0:                       1,
		time.Millisecond:        1,
		time.Second:             1,
		time.Second + 1:         2,
		15 * time.Minute:        900,
		15*time.Minute - 500e6:  900,
		-time.Second:            1,
		90*time.Second + 999e6:  91,
		14*time.Minute + 1e9/10: 841,
	}
	for in, want := range tests {
		if got := RetryAfterSeconds(in); got != want {
			t.Errorf("RetryAfterSeconds(%v) = %d, want %d", in, got, want)
		}
	}
}

func TestHashSlotWait(t *testing.T) {
	hash, err := HashPassword(t.Context(), "whatever-password", Params{Memory: 64, Time: 1, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	// Free slots, but the request is gone: give up without hashing.
	for range 20 {
		if ok, err := VerifyPassword(cancelled, "whatever-password", hash); ok || !errors.Is(err, ErrBusy) {
			t.Fatalf("VerifyPassword(cancelled) = %v, %v; want ErrBusy", ok, err)
		}
		if _, err := HashPassword(cancelled, "whatever-password", Params{Memory: 64, Time: 1, Threads: 1}); !errors.Is(err, ErrBusy) {
			t.Fatalf("HashPassword(cancelled) error = %v, want ErrBusy", err)
		}
	}

	// Every slot taken: give up after slotWait.
	for range cap(hashSlots) {
		hashSlots <- struct{}{}
	}
	defer func() {
		for range cap(hashSlots) {
			<-hashSlots
		}
	}()
	defer func(d time.Duration) { slotWait = d }(slotWait)
	slotWait = 20 * time.Millisecond
	if _, err := VerifyPassword(t.Context(), "whatever-password", hash); !errors.Is(err, ErrBusy) {
		t.Errorf("VerifyPassword(slots full) error = %v, want ErrBusy", err)
	}
}
