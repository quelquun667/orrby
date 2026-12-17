package filecrypt

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const recoveryExample = "ORRBY-FILES-KEY-1-AAAQ-EAYE-AUDA-OCAJ-BIFQ-YDIO-B4IB-CEQT-CQKR-MFYY-DENB-WHA5-DYP2-JCVF-DE"

func TestRecoveryExample(t *testing.T) {
	if got := EncodeRecovery(seq(0, 32)); got != recoveryExample {
		t.Fatalf("EncodeRecovery = %s", got)
	}
	if KeyID(seq(0, 32)) != "9e4d0b08ef4dbef7" {
		t.Fatalf("KeyID = %s", KeyID(seq(0, 32)))
	}
	key, err := DecodeRecovery(recoveryExample)
	if err != nil || !bytes.Equal(key, seq(0, 32)) {
		t.Fatalf("DecodeRecovery: %v", err)
	}
}

func TestRecoveryRoundTrip(t *testing.T) {
	for range 200 {
		key := randomBytes(t, 32)
		text := EncodeRecovery(key)
		if len(text) != len("ORRBY-FILES-KEY-1-")+58+14 {
			t.Fatalf("length %d", len(text))
		}
		// Case, spaces, line breaks and dashes do not count.
		loose := strings.ToLower(text[:30]) + " \n" + strings.ReplaceAll(text[30:], "-", " ")
		for _, in := range []string{text, loose, "\n  " + text + "  \r\n"} {
			got, err := DecodeRecovery(in)
			if err != nil || !bytes.Equal(got, key) {
				t.Fatalf("DecodeRecovery(%q): %v", in, err)
			}
		}
	}
	// The recovery file reads back.
	key := randomBytes(t, 32)
	name, body := RecoveryFile(key, time.Date(2026, 12, 17, 23, 0, 0, 0, time.UTC))
	if name != "orrby-files-key-2026-12-17.txt" {
		t.Fatalf("name %s", name)
	}
	if !strings.HasPrefix(string(body), "# Orrby files key (recovery key)\n# Key id: "+KeyID(key)+"\n# Made: 2026-12-17\n#\n") ||
		!strings.HasSuffix(string(body), "\n\n"+EncodeRecovery(key)+"\n") ||
		!strings.Contains(string(body), "#   orrby files-key decrypt --key <this file> --in <object> --out <file>\n") {
		t.Fatalf("body:\n%s", body)
	}
	got, err := DecodeRecovery(string(body))
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("DecodeRecovery(file): %v", err)
	}
}

// Each character changed, one at a time: refused.
func TestRecoveryChecksum(t *testing.T) {
	for i := range len(recoveryExample) {
		b := []byte(recoveryExample)
		if b[i] == 'A' {
			b[i] = 'B'
		} else {
			b[i] = 'A'
		}
		if key, err := DecodeRecovery(string(b)); err == nil {
			t.Errorf("character %d changed (%s): accepted, key of %d bytes", i, b, len(key))
		}
	}
	// A typo in the key: the checksum says so.
	typo := strings.Replace(recoveryExample, "-AAAQ-", "-AAAR-", 1)
	if _, err := DecodeRecovery(typo); !errors.Is(err, ErrRecoveryChecksum) {
		t.Errorf("typo: %v, want ErrRecoveryChecksum", err)
	}
	// The last character's 2 unused bits: the text must be the encoding.
	for _, last := range []string{"DF", "DG", "DH"} {
		if _, err := DecodeRecovery(strings.TrimSuffix(recoveryExample, "DE") + last); !errors.Is(err, ErrRecoveryFormat) {
			t.Errorf("…%s: %v, want ErrRecoveryFormat", last, err)
		}
	}
	for _, bad := range []string{"", "hello", recoveryExample + "A", recoveryExample[:len(recoveryExample)-1], strings.Replace(recoveryExample, "AAAQ", "AA1Q", 1)} {
		if _, err := DecodeRecovery(bad); !errors.Is(err, ErrRecoveryFormat) {
			t.Errorf("%q: %v, want ErrRecoveryFormat", bad, err)
		}
	}
}

func TestRecoveryPrefix(t *testing.T) {
	if _, err := DecodeRecovery(strings.Replace(recoveryExample, "KEY-1-", "KEY-2-", 1)); !errors.Is(err, ErrRecoveryFormat) {
		t.Errorf("version 2: %v", err)
	}
	if key, err := DecodeRecovery(strings.ToLower(recoveryExample)); err != nil || !bytes.Equal(key, seq(0, 32)) {
		t.Errorf("lower case: %v", err)
	}
	// Comment lines are skipped, even one that names the prefix.
	text := "# ORRBY-FILES-KEY-2-not-this-one\n\n" + recoveryExample + "\n"
	if _, err := DecodeRecovery(text); err != nil {
		t.Errorf("after a comment: %v", err)
	}
}

// R2: no key in a %v, an error or a log line.
func TestNoKeyInFormat(t *testing.T) {
	key := seq(0x10, 32)
	ring, err := NewKeyring(map[string][]byte{KeyID(key): key})
	if err != nil {
		t.Fatal(err)
	}
	s := testSealer(t, ring)
	secrets := []string{
		fmt.Sprintf("%x", key), fmt.Sprintf("%X", key), b64.EncodeToString(key),
		strings.TrimRight(strings.ReplaceAll(EncodeRecovery(key)[18:], "-", ""), "="),
		fmt.Sprintf("%v", key), fmt.Sprintf("%#v", key),
	}
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	log.Info("ring", "ring", ring, "sealer", s)
	slog.New(slog.NewJSONHandler(&logs, nil)).Info("ring", "ring", ring, "sealer", s)
	out := logs.String() + ring.String() + ring.GoString() + s.String() + s.GoString() + "\n"
	for _, v := range []any{ring, s, *ring, *s, []any{ring}, map[string]any{"s": s}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%q"} {
			out += fmt.Sprintf(verb, v) + "\n"
		}
	}
	if !strings.Contains(out, KeyID(key)) {
		t.Fatalf("the id is not shown: %s", out)
	}
	low := strings.ToLower(out)
	for _, secret := range secrets {
		if strings.Contains(out, secret) || strings.Contains(low, strings.ToLower(secret)) {
			t.Fatalf("key material in:\n%s", out)
		}
	}
}
