package filecrypt

import (
	"bytes"
	"io"
	"testing"

	"filippo.io/age"
)

func ageFile(t *testing.T, r age.Recipient) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, "a person's own file"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// F8: one case per line of the table, in its order.
func TestClassify(t *testing.T) {
	ring, err := NewKeyring(map[string][]byte{"9e4d0b08ef4dbef7": seq(0, 32)})
	if err != nil {
		t.Fatal(err)
	}
	const id = "9e4d0b08ef4dbef7"
	obj := sealAll(t, testSealer(t, ring), randomBytes(t, 70000))
	size := int64(len(obj))
	first := obj[:FirstWindow]
	edit := func(at int, s string) []byte {
		b := bytes.Clone(first)
		copy(b[at:], s)
		return b
	}
	other := func(at int) []byte { // another base64 character in place
		b := bytes.Clone(first)
		if b[at] == 'A' {
			b[at] = 'B'
		} else {
			b[at] = 'A'
		}
		return b
	}
	x25519, err := age.GenerateX25519Identity() //nolint:staticcheck // a person's X25519 file, as people still make them
	if err != nil {
		t.Fatal(err)
	}
	scrypt, err := age.NewScryptRecipient("a passphrase")
	if err != nil {
		t.Fatal(err)
	}
	scrypt.SetWorkFactor(10)
	orrbyOpen := []byte("age-encryption.org/v1\n-> orrby-open 1\nAAECAwQFBgcICQoLDA0ODw\n--- " +
		"PkCyfnER7COhXxOplcx8XKfkKYN2TBluZsk6FXfP6TE\n" + string(make([]byte, 100)))
	twoStanzas := bytes.Clone(first)
	copy(twoStanzas[line4Start:], "-> X25519 a\n")
	another := testRing(t)
	short := sealAll(t, testSealer(t, ring), []byte("Orrby\n"))[:202]

	for _, c := range []struct {
		name   string
		prefix []byte
		size   int64
		ring   *Keyring
		want   Kind
	}{
		// 1. Not an age file.
		{"plain text", []byte("hello, world"), 12, ring, Kind{Class: Plain}},
		{"empty object", nil, 0, ring, Kind{Class: Plain}},
		{"age intro cut", []byte("age-encryption.org/v"), 20, ring, Kind{Class: Plain}},
		// 2. An age file that is not ours.
		{"X25519 .age", ageFile(t, x25519.Recipient()), 300, ring, Kind{Class: Plain}},
		{"scrypt .age", ageFile(t, scrypt), 300, ring, Kind{Class: Plain}},
		{"orrby-open archive", orrbyOpen, int64(len(orrbyOpen)), ring, Kind{Class: Plain}},
		// 3. Our stanza, badly formed.
		{"version 2", edit(line2Start+15, "2"), size, ring, Kind{Class: Damaged}},
		{"id in capitals", edit(line2Start+17, "9E4D0B08EF4DBEF7"), size, ring, Kind{Class: Damaged}},
		{"id not hex", edit(line2Start+17, "9e4d0b08ef4dbefz"), size, ring, Kind{Class: Damaged}},
		{"four arguments", edit(line2Start+17, "9e4d0b08 f4dbef7"), size, ring, Kind{Class: Damaged}},
		{"salt not base64", edit(line2Start+40, "*"), size, ring, Kind{Class: Damaged}},
		{"two stanzas", twoStanzas, size, ring, Kind{Class: Damaged}},
		{"body line too long", edit(line4Start-1, "A"), size, ring, Kind{Class: Damaged}},
		{"no footer", edit(line4Start, "-->"), size, ring, Kind{Class: Damaged}},
		{"shorter than the payload start", first[:PayloadStart-1], PayloadStart - 1, ring, Kind{Class: Damaged}},
		{"stanza start cut", []byte("age-encryption.org/v1\n-> orrby-fi"), 300, ring, Kind{Class: Damaged}},
		// 2 again: a whole object that ends inside our stanza's start is a
		// person's file (C1 of the 1.12.0 review, A-M5).
		{"whole: age intro only", []byte("age-encryption.org/v1\n"), 22, ring, Kind{Class: Plain}},
		{"whole: arrow", []byte("age-encryption.org/v1\n->"), 24, ring, Kind{Class: Plain}},
		{"whole: orrby", []byte("age-encryption.org/v1\n-> orrby"), 30, ring, Kind{Class: Plain}},
		{"whole: stanza start but one", []byte("age-encryption.org/v1\n-> orrby-files"), 36, ring, Kind{Class: Plain}},
		// 4. An impossible size.
		{"impossible size", first, 65745, ring, Kind{Class: Damaged}},
		{"202 bytes", short, 202, ring, Kind{Class: Damaged}},
		// 5. The ring is locked.
		{"nil ring", first, size, nil, Kind{Class: Locked, KeyID: id}},
		{"zero ring", first, size, &Keyring{}, Kind{Class: Locked, KeyID: id}},
		// 6. Another key.
		{"unknown key", first, size, another, Kind{Class: UnknownKey, KeyID: id}},
		// 7. The envelope or the MAC.
		{"envelope", other(line3Start + 5), size, ring, Kind{Class: Damaged}},
		{"salt changed", other(line2Start + 40), size, ring, Kind{Class: Damaged}},
		{"mac", other(macStart + 5), size, ring, Kind{Class: Damaged}},
		// 8. Ours.
		{"ours", first, size, ring, Kind{Class: Ours, KeyID: id}},
		{"ours, header only", obj[:PayloadStart], size, ring, Kind{Class: Ours, KeyID: id}},
	} {
		if got := Classify(c.prefix, c.size, c.ring); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
