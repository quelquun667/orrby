package auth

import (
	"strings"
	"testing"
	"time"
)

// rfcSecret is the SHA-1 seed of RFC 6238 appendix B.
var rfcSecret = []byte("12345678901234567890")

// TestHOTPRFC6238Vectors checks the SHA-1 test vectors of RFC 6238
// appendix B (8 digits), and that 6 digits are their last 6.
func TestHOTPRFC6238Vectors(t *testing.T) {
	vectors := []struct {
		unix int64
		code string
	}{
		{59, "94287082"},
		{1111111109, "07081804"},
		{1111111111, "14050471"},
		{1234567890, "89005924"},
		{2000000000, "69279037"},
		{20000000000, "65353130"},
	}
	for _, v := range vectors {
		step := TOTPStep(time.Unix(v.unix, 0))
		if got := HOTP(rfcSecret, step, 8); got != v.code {
			t.Errorf("HOTP(T=%d, 8) = %s, want %s", v.unix, got, v.code)
		}
		if got := HOTP(rfcSecret, step, 6); got != v.code[2:] {
			t.Errorf("HOTP(T=%d, 6) = %s, want %s", v.unix, got, v.code[2:])
		}
	}
}

func TestCheckSecondFactorTOTPWindow(t *testing.T) {
	now := time.Unix(1111111111, 0)
	cur := TOTPStep(now)
	f := Factor{UserID: 1, Secret: rfcSecret}
	for _, d := range []int64{-1, 0, 1} {
		code := HOTP(rfcSecret, cur+d, 6)
		got := CheckSecondFactor(f, code, now)
		if got.Kind != FactorTOTP || got.Step != cur+d {
			t.Errorf("step %+d: got %+v, want TOTP step %d", d, got, cur+d)
		}
	}
	for _, d := range []int64{-2, 2, 10} {
		if got := CheckSecondFactor(f, HOTP(rfcSecret, cur+d, 6), now); got.Kind != FactorWrong {
			t.Errorf("step %+d outside the window: got %+v", d, got)
		}
	}
	// Spaces are allowed ("123 456").
	code := HOTP(rfcSecret, cur, 6)
	if got := CheckSecondFactor(f, code[:3]+" "+code[3:], now); got.Kind != FactorTOTP {
		t.Errorf("code with a space: got %+v", got)
	}
	// The 8-digit form is not accepted.
	if got := CheckSecondFactor(f, HOTP(rfcSecret, cur, 8), now); got.Kind != FactorWrong {
		t.Errorf("8 digits: got %+v", got)
	}
}

func TestCheckSecondFactorNeverTheSameStepTwice(t *testing.T) {
	now := time.Unix(2000000000, 0)
	cur := TOTPStep(now)
	code := HOTP(rfcSecret, cur, 6)
	f := Factor{Secret: rfcSecret, LastStep: cur}
	if got := CheckSecondFactor(f, code, now); got.Kind != FactorWrong {
		t.Errorf("step already used: got %+v", got)
	}
	// A later step still works, an earlier one never does.
	if got := CheckSecondFactor(f, HOTP(rfcSecret, cur+1, 6), now); got.Kind != FactorTOTP || got.Step != cur+1 {
		t.Errorf("next step: got %+v", got)
	}
	if got := CheckSecondFactor(f, HOTP(rfcSecret, cur-1, 6), now); got.Kind != FactorWrong {
		t.Errorf("earlier step after a later one: got %+v", got)
	}
}

func TestCheckSecondFactorUnavailableSecret(t *testing.T) {
	now := time.Unix(59, 0)
	f := Factor{UserID: 3, Recovery: [][]byte{HashRecoveryCode(3, "ABCD-EFGH-JKMN")}}
	if got := CheckSecondFactor(f, "123456", now); got.Kind != FactorUnavailable {
		t.Errorf("no secret, 6 digits: got %+v", got)
	}
	// A recovery code still works without the secret.
	if got := CheckSecondFactor(f, "abcd efgh jkmn", now); got.Kind != FactorRecovery || got.Index != 0 {
		t.Errorf("recovery code without secret: got %+v", got)
	}
}

func TestCheckSecondFactorRecoveryCodes(t *testing.T) {
	codes, err := NewRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != RecoveryCodeCount {
		t.Fatalf("got %d codes", len(codes))
	}
	f := Factor{UserID: 7, Secret: rfcSecret}
	for _, c := range codes {
		f.Recovery = append(f.Recovery, HashRecoveryCode(7, c))
	}
	now := time.Now()
	got := CheckSecondFactor(f, strings.ToLower(codes[4]), now)
	if got.Kind != FactorRecovery || got.Index != 4 {
		t.Errorf("lower-case code 4: got %+v", got)
	}
	// Used codes are not in the list any more: the caller passes only the
	// unused ones.
	f.Recovery = append(f.Recovery[:4:4], f.Recovery[5:]...)
	if got := CheckSecondFactor(f, codes[4], now); got.Kind != FactorWrong {
		t.Errorf("used code: got %+v", got)
	}
	// Bound to the user: another user's hash of the same code does not match.
	other := Factor{UserID: 8, Recovery: [][]byte{HashRecoveryCode(7, codes[0])}}
	if got := CheckSecondFactor(other, codes[0], now); got.Kind != FactorWrong {
		t.Errorf("code of another user: got %+v", got)
	}
	for _, typed := range []string{"", "12345", "ABCD-EFGH-JKM", strings.Repeat("A", 100)} {
		if got := CheckSecondFactor(f, typed, now); got.Kind != FactorWrong {
			t.Errorf("%q: got %+v", typed, got)
		}
	}
}

func TestTOTPSecretAndURI(t *testing.T) {
	raw, enc, err := NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 20 || len(enc) != 32 || strings.Contains(enc, "=") {
		t.Fatalf("secret %d bytes, %q", len(raw), enc)
	}
	back, err := DecodeTOTPSecret(enc)
	if err != nil || string(back) != string(raw) {
		t.Fatalf("decode: %v", err)
	}
	uri := TOTPURI("Orrby", "alex", enc)
	want := "otpauth://totp/Orrby:alex?algorithm=SHA1&digits=6&issuer=Orrby&period=30&secret=" + enc
	if uri != want {
		t.Errorf("uri = %s\nwant  %s", uri, want)
	}
}
