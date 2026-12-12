package agecrypt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	"filippo.io/age"
)

// stanzasRecipient writes the recipients its function makes of the key.
type stanzasRecipient func(fileKey []byte) []*age.Stanza

func (r stanzasRecipient) Wrap(fileKey []byte) ([]*age.Stanza, error) { return r(fileKey), nil }

// sealFor writes plain as an age file for recipient r.
func sealFor(t *testing.T, r age.Recipient, plain []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := age.Encrypt(&out, r)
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

func sealOpen(t *testing.T, plain []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := EncryptOpen(&out)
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

// countDerive counts the key derivations until the test ends.
func countDerive(t *testing.T) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	testHookDerive = func(start bool) {
		if start {
			n.Add(1)
		}
	}
	t.Cleanup(func() { testHookDerive = nil })
	return &n
}

func TestKindOf(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 16)
	open := func(args []string, body []byte) *age.Stanza {
		return &age.Stanza{Type: OpenStanzaType, Args: args, Body: body}
	}
	scrypt := &age.Stanza{Type: "scrypt", Args: []string{"c2FsdA", "18"}, Body: make([]byte, 32)}
	cases := []struct {
		name    string
		stanzas []*age.Stanza
		want    Kind
		err     error
	}{
		{"scrypt", []*age.Stanza{scrypt}, KindPassphrase, nil},
		{"open", []*age.Stanza{open([]string{"1"}, key)}, KindOpen, nil},
		{"none", nil, 0, ErrNotPassphrase},
		{"nil stanza", []*age.Stanza{nil}, 0, ErrNotPassphrase},
		{"scrypt then open", []*age.Stanza{scrypt, open([]string{"1"}, key)}, 0, ErrNotPassphrase},
		{"open then scrypt", []*age.Stanza{open([]string{"1"}, key), scrypt}, 0, ErrNotPassphrase},
		{"open twice", []*age.Stanza{open([]string{"1"}, key), open([]string{"1"}, key)}, 0, ErrNotPassphrase},
		{"open, 15 bytes", []*age.Stanza{open([]string{"1"}, key[:15])}, 0, ErrNotPassphrase},
		{"open, 17 bytes", []*age.Stanza{open([]string{"1"}, append(bytes.Clone(key), 0))}, 0, ErrNotPassphrase},
		{"open, no body", []*age.Stanza{open([]string{"1"}, nil)}, 0, ErrNotPassphrase},
		{"open, argument 2", []*age.Stanza{open([]string{"2"}, key)}, 0, ErrNotPassphrase},
		{"open, no argument", []*age.Stanza{open(nil, key)}, 0, ErrNotPassphrase},
		{"open, two arguments", []*age.Stanza{open([]string{"1", "1"}, key)}, 0, ErrNotPassphrase},
		{"open, a scrypt's arguments", []*age.Stanza{open([]string{"c2FsdA", "18"}, make([]byte, 32))}, 0, ErrNotPassphrase},
		{"newer orrby", []*age.Stanza{{Type: "orrby-zzz", Args: []string{"1"}, Body: key}}, 0, ErrUnknownKind},
		{"newer orrby, two", []*age.Stanza{{Type: "orrby-zzz"}, {Type: "orrby-zzz"}}, 0, ErrNotPassphrase},
		{"x25519", []*age.Stanza{{Type: "X25519", Args: []string{"x"}, Body: make([]byte, 32)}}, 0, ErrNotPassphrase},
		{"Orrby in capitals", []*age.Stanza{{Type: "Orrby-open", Args: []string{"1"}, Body: key}}, 0, ErrNotPassphrase},
	}
	for _, c := range cases {
		got, err := KindOf(c.stanzas)
		if got != c.want || !errors.Is(err, c.err) || (c.err == nil) != (err == nil) {
			t.Errorf("%s: KindOf = %v, %v; want %v, %v", c.name, got, err, c.want, c.err)
		}
	}
}

// A file without a passphrase reads back with any passphrase or none,
// without a key derivation; Decrypt (the personal archive) refuses it.
func TestOpenRoundTrip(t *testing.T) {
	derived := countDerive(t)
	big := bytes.Repeat([]byte("orrby "), 50_000)
	for _, plain := range [][]byte{nil, []byte("hello"), big} {
		sealed := sealOpen(t, plain)
		if line := strings.SplitN(string(sealed), "\n", 3)[1]; line != "-> orrby-open 1" {
			t.Fatalf("recipient line %q", line)
		}
		for _, p := range []string{"", pass, "anything else"} {
			r, kind, err := DecryptAny(t.Context(), bytes.NewReader(sealed), p)
			if err != nil || kind != KindOpen {
				t.Fatalf("DecryptAny(%q) = %v, %v", p, kind, err)
			}
			got, err := io.ReadAll(r)
			if err != nil || !bytes.Equal(got, plain) {
				t.Fatalf("read %d bytes of %d, %v", len(got), len(plain), err)
			}
		}
		if _, err := Decrypt(bytes.NewReader(sealed), pass); !errors.Is(err, ErrNotPassphrase) {
			t.Errorf("Decrypt of a file without a passphrase = %v, want ErrNotPassphrase", err)
		}
	}
	if derived.Load() != 0 {
		t.Errorf("%d key derivations for files without a passphrase", derived.Load())
	}
}

// A file with a passphrase: opened with it, refused without one before any
// derivation, refused with a wrong one.
func TestDecryptAnyPassphrase(t *testing.T) {
	sealed := encrypt(t, []byte("hello"), pass)
	derived := countDerive(t)
	if _, kind, err := DecryptAny(t.Context(), bytes.NewReader(sealed), ""); !errors.Is(err, ErrPassphraseNeeded) || kind != KindPassphrase {
		t.Errorf("no passphrase: %v, %v; want ErrPassphraseNeeded", kind, err)
	}
	if derived.Load() != 0 {
		t.Error("a key was derived without a passphrase")
	}
	if _, _, err := DecryptAny(t.Context(), bytes.NewReader(sealed), "wrong passphrase!"); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("wrong passphrase: %v", err)
	}
	r, kind, err := DecryptAny(t.Context(), bytes.NewReader(sealed), pass)
	if err != nil || kind != KindPassphrase {
		t.Fatalf("DecryptAny = %v, %v", kind, err)
	}
	if got, err := io.ReadAll(r); err != nil || string(got) != "hello" {
		t.Errorf("read %q, %v", got, err)
	}
	if _, _, err := DecryptAny(t.Context(), strings.NewReader("plain text"), pass); !errors.Is(err, ErrNotAge) {
		t.Errorf("not age: %v", err)
	}
}

// A file without a passphrase never waits for keyLock: it opens while
// another key is derived, even with a context already done.
func TestOpenNeverTakesTheLock(t *testing.T) {
	sealed := sealOpen(t, []byte("hello"))
	release := HoldKeyLockForTests()
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r, kind, err := DecryptAny(ctx, bytes.NewReader(sealed), pass)
	if err != nil || kind != KindOpen {
		t.Fatalf("DecryptAny while the lock is held = %v, %v", kind, err)
	}
	if got, err := io.ReadAll(r); err != nil || string(got) != "hello" {
		t.Errorf("read %q, %v", got, err)
	}
	// A file with a passphrase does wait.
	if _, _, err := DecryptAny(ctx, bytes.NewReader(encryptUnlocked(t)), pass); !errors.Is(err, context.Canceled) {
		t.Errorf("DecryptAny of a file with a passphrase = %v, want the context's error", err)
	}
}

// encryptUnlocked is a file with a passphrase made while the test holds
// keyLock: a scrypt recipient that skips the lock.
func encryptUnlocked(t *testing.T) []byte {
	t.Helper()
	r, err := age.NewScryptRecipient(pass)
	if err != nil {
		t.Fatal(err)
	}
	r.SetWorkFactor(workFactor)
	return sealFor(t, r, []byte("hello"))
}

// A header changed in any way never opens as a file without a passphrase.
func TestDamagedHeaders(t *testing.T) {
	sealed := encrypt(t, []byte("hello"), pass)
	open := sealOpen(t, []byte("hello"))
	macAt := func(b []byte) int { return bytes.Index(b, []byte("\n--- ")) + 5 }
	flip := func(b []byte, at int) []byte {
		b = bytes.Clone(b)
		if b[at] == 'A' {
			b[at] = 'B'
		} else {
			b[at] = 'A'
		}
		return b
	}
	asOpen := bytes.Replace(sealed, []byte("-> scrypt "), []byte("-> orrby-open "), 1)
	saltAt := len(Magic) + len("-> scrypt ")
	keyAt := bytes.Index(open, []byte("orrby-open 1\n")) + len("orrby-open 1\n")
	cases := []struct {
		name string
		file []byte
		want error // nil: any error
	}{
		{"scrypt renamed orrby-open", asOpen, ErrNotPassphrase},
		{"scrypt, a byte of the MAC", flip(sealed, macAt(sealed)), nil},
		{"scrypt, a byte of the salt", flip(sealed, saltAt), nil},
		{"open, a byte of the MAC", flip(open, macAt(open)), nil},
		{"open, a byte of the key", flip(open, keyAt), nil},
		{"open, argument 2", bytes.Replace(open, []byte("orrby-open 1\n"), []byte("orrby-open 2\n"), 1), ErrNotPassphrase},
	}
	for _, c := range cases {
		for _, p := range []string{pass, ""} {
			r, _, err := DecryptAny(t.Context(), bytes.NewReader(c.file), p)
			if err == nil {
				got, rerr := io.ReadAll(r)
				t.Errorf("%s (passphrase %q): opened, read %q, %v", c.name, p, got, rerr)
				continue
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("%s (passphrase %q): %v, want %v", c.name, p, err, c.want)
			}
		}
	}
	// A changed byte of the content is found before it is given out.
	damaged := bytes.Clone(open)
	damaged[len(damaged)-3] ^= 1
	r, _, err := DecryptAny(t.Context(), bytes.NewReader(damaged), "")
	if err == nil {
		got, rerr := io.ReadAll(r)
		if rerr == nil || len(got) != 0 {
			t.Errorf("a damaged chunk gave %q, %v", got, rerr)
		}
	}
}

// Two recipients, or a recipient of a newer Orrby, are refused by DecryptAny.
func TestDecryptAnyRecipients(t *testing.T) {
	scrypt, err := age.NewScryptRecipient(pass)
	if err != nil {
		t.Fatal(err)
	}
	scrypt.SetWorkFactor(workFactor)
	both := sealFor(t, stanzasRecipient(func(k []byte) []*age.Stanza {
		s, err := scrypt.Wrap(k)
		if err != nil {
			t.Fatal(err)
		}
		return append(s, &age.Stanza{Type: OpenStanzaType, Args: []string{"1"}, Body: k})
	}), []byte("hello"))
	newer := sealFor(t, stanzasRecipient(func(k []byte) []*age.Stanza {
		return []*age.Stanza{{Type: "orrby-zzz", Args: []string{"1"}, Body: k}}
	}), []byte("hello"))
	for _, p := range []string{pass, ""} {
		if _, _, err := DecryptAny(t.Context(), bytes.NewReader(both), p); !errors.Is(err, ErrNotPassphrase) {
			t.Errorf("scrypt and orrby-open: %v", err)
		}
		if _, _, err := DecryptAny(t.Context(), bytes.NewReader(newer), p); !errors.Is(err, ErrUnknownKind) {
			t.Errorf("orrby-zzz: %v", err)
		}
	}
	if k, err := HeaderKind(bytes.NewReader(both)); !errors.Is(err, ErrNotPassphrase) {
		t.Errorf("HeaderKind of two recipients = %v, %v", k, err)
	}
	if k, err := HeaderKind(bytes.NewReader(newer)); !errors.Is(err, ErrUnknownKind) {
		t.Errorf("HeaderKind of orrby-zzz = %v, %v", k, err)
	}
}

// countingReader counts the bytes read from it.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// HeaderKind reads the header alone: at most 4 KiB, no derivation.
func TestHeaderKind(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 1<<20)
	sealed := encrypt(t, big, pass)
	open := sealOpen(t, big)
	derived := countDerive(t)
	for _, c := range []struct {
		file []byte
		want Kind
	}{{sealed, KindPassphrase}, {open, KindOpen}} {
		r := &countingReader{r: bytes.NewReader(c.file)}
		if got, err := HeaderKind(r); got != c.want || err != nil {
			t.Errorf("HeaderKind = %v, %v; want %v", got, err, c.want)
		}
		if r.n > headerLimit {
			t.Errorf("read %d bytes", r.n)
		}
	}
	if derived.Load() != 0 {
		t.Error("HeaderKind derived a key")
	}
	headerEnd := bytes.Index(open, []byte("\n--- ")) + 2
	for name, b := range map[string][]byte{
		"empty":           nil,
		"half the magic":  []byte(Magic[:10]),
		"cut in a header": open[:headerEnd],
	} {
		if _, err := HeaderKind(bytes.NewReader(b)); !errors.Is(err, ErrNotAge) || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: %v, want ErrNotAge and ErrUnexpectedEOF", name, err)
		}
	}
	long := []byte(Magic + "-> orrby-open 1\n" + strings.Repeat("A", 64) + "\n")
	for len(long) < 2*headerLimit {
		long = append(long, []byte("-> x "+strings.Repeat("y", 60)+"\n")...)
	}
	for name, b := range map[string][]byte{
		"plain text":        []byte("plain text, not an age file at all"),
		"a header too long": long,
	} {
		if _, err := HeaderKind(bytes.NewReader(b)); !errors.Is(err, ErrNotAge) || errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: %v, want ErrNotAge alone", name, err)
		}
	}
}
