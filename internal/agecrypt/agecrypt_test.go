package agecrypt

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"testing"

	"filippo.io/age"
)

const pass = "correct horse battery"

func TestMain(m *testing.M) {
	restore := SetWorkFactorForTests(10)
	defer restore()
	m.Run()
}

func encrypt(t *testing.T, plain []byte, passphrase string) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := Encrypt(&out, passphrase)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestRoundTrip(t *testing.T) {
	big := make([]byte, 3<<20+12345)
	_, _ = rand.Read(big)
	for _, plain := range [][]byte{nil, []byte("hello"), big} {
		enc := encrypt(t, plain, pass)
		if !IsAge(enc) {
			t.Fatalf("IsAge(%q) = false", enc[:20])
		}
		r, err := Decrypt(bytes.NewReader(enc), pass)
		if err != nil {
			t.Fatalf("Decrypt: %v", err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("round trip of %d bytes: got %d bytes, err %v", len(plain), len(got), err)
		}
	}
}

// The header carries the work factor the files are written with.
func TestEncryptWorkFactor(t *testing.T) {
	enc := encrypt(t, []byte("x"), pass)
	if line := strings.SplitN(string(enc), "\n", 3)[1]; !strings.HasPrefix(line, "-> scrypt ") || !strings.HasSuffix(line, " 10") {
		t.Errorf("stanza line = %q", line)
	}
	if WorkFactor != 18 || MaxWorkFactor != WorkFactor {
		t.Errorf("WorkFactor = %d, MaxWorkFactor = %d", WorkFactor, MaxWorkFactor)
	}
}

func TestWrongPassphrase(t *testing.T) {
	enc := encrypt(t, []byte("secret"), pass)
	_, err := Decrypt(bytes.NewReader(enc), pass+"!")
	if !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("Decrypt with a wrong passphrase: %v, want ErrWrongPassphrase", err)
	}
}

func TestNotAge(t *testing.T) {
	for _, in := range []string{"", "PK\x03\x04", "age-encryption.org/v2\nxx", "-----BEGIN AGE ENCRYPTED FILE-----\n"} {
		if _, err := Decrypt(strings.NewReader(in), pass); !errors.Is(err, ErrNotAge) {
			t.Errorf("Decrypt(%q) = %v, want ErrNotAge", in, err)
		}
		if IsAge([]byte(in)) {
			t.Errorf("IsAge(%q) = true", in)
		}
	}
}

// A file encrypted for a key, not a passphrase, is told apart from a wrong
// passphrase.
func TestKeyFileRefused(t *testing.T) {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w, err := age.Encrypt(&out, id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("x"))
	_ = w.Close()
	if _, err := Decrypt(&out, pass); !errors.Is(err, ErrNotPassphrase) {
		t.Errorf("Decrypt of a key file = %v, want ErrNotPassphrase", err)
	}
}

// A header asking for more work than MaxWorkFactor is refused before any
// scrypt work (the header's MAC is checked after).
func TestWorkFactorOverBound(t *testing.T) {
	enc := encrypt(t, []byte("secret"), pass)
	for _, logN := range []string{"19", "22", "40"} {
		bad := bytes.Replace(enc, []byte(" 10\n"), []byte(" "+logN+"\n"), 1)
		if bytes.Equal(bad, enc) {
			t.Fatal("work factor not found in the header")
		}
		if _, err := Decrypt(bytes.NewReader(bad), pass); !errors.Is(err, ErrWorkFactor) {
			t.Errorf("work factor %s: %v, want ErrWorkFactor", logN, err)
		}
	}
}

var errBad = errors.New("any error")

func TestCheckStanzas(t *testing.T) {
	s := func(typ string, args ...string) *age.Stanza { return &age.Stanza{Type: typ, Args: args} }
	for _, c := range []struct {
		name    string
		stanzas []*age.Stanza
		want    error // nil, a sentinel, or errBad for any other error
	}{
		{"at the bound", []*age.Stanza{s("scrypt", "salt", "18")}, nil},
		{"low", []*age.Stanza{s("scrypt", "salt", "1")}, nil},
		{"one over", []*age.Stanza{s("scrypt", "salt", "19")}, ErrWorkFactor},
		{"leading zero", []*age.Stanza{s("scrypt", "salt", "018")}, errBad},
		{"zero", []*age.Stanza{s("scrypt", "salt", "0")}, errBad},
		{"sign", []*age.Stanza{s("scrypt", "salt", "+9")}, errBad},
		{"args", []*age.Stanza{s("scrypt", "salt")}, errBad},
		{"key", []*age.Stanza{s("X25519", "share")}, ErrNotPassphrase},
		{"two", []*age.Stanza{s("scrypt", "salt", "10"), s("X25519", "share")}, ErrNotPassphrase},
		{"none", nil, ErrNotPassphrase},
	} {
		err := checkStanzas(c.stanzas, MaxWorkFactor)
		switch {
		case c.want == nil && err != nil, c.want == errBad && err == nil,
			c.want != nil && c.want != errBad && !errors.Is(err, c.want):
			t.Errorf("%s: checkStanzas = %v, want %v", c.name, err, c.want)
		}
	}
}

// A cut stream fails when read, within a chunk, at the end of one, or in
// the header, and never reads as a complete file.
func TestTruncated(t *testing.T) {
	plain := make([]byte, 200<<10)
	_, _ = rand.Read(plain)
	enc := encrypt(t, plain, pass)
	body := bytes.Index(enc, []byte("\n---")) + 1
	body += bytes.IndexByte(enc[body:], '\n') + 1 + 16 // the MAC line, then the nonce
	chunk := 64<<10 + 16
	for _, cut := range []int{len(enc) - 1, len(enc) - 100, body + 2*chunk, body + chunk, body - 20, 30} {
		r, err := Decrypt(bytes.NewReader(enc[:cut]), pass)
		if err != nil {
			continue
		}
		if _, err := io.ReadAll(r); err == nil {
			t.Errorf("cut at %d of %d: read without an error", cut, len(enc))
		}
	}
}
