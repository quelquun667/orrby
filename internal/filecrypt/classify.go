package filecrypt

import (
	"bytes"
	"crypto/hmac"
)

// Class is what the first bytes of an object say it is.
type Class int

// The classes of an object.
const (
	Plain      Class = iota // not one of our objects (a person's .age file included)
	Ours                    // sealed under a key of the ring
	UnknownKey              // sealed under a key the ring does not have
	Locked                  // sealed, but the ring is locked
	Damaged                 // our header, but it does not hold together
)

// Kind is the class of an object; KeyID for Ours, UnknownKey and Locked.
type Kind struct {
	Class Class
	KeyID string
}

// Classify reads the first bytes of an object (all of them when it is
// shorter than HeaderSize + 16), with the size of the whole object. It
// never reads or writes anything else.
func Classify(prefix []byte, size int64, ring *Keyring) Kind {
	// 1. Not an age file.
	if !bytes.HasPrefix(prefix, []byte(ageIntro)) {
		return Kind{Class: Plain}
	}
	// 2. An age file, but not ours (X25519, scrypt, orrby-open...). A
	// read cut inside our stanza's start is a damaged object of ours; a
	// whole object that ends there is a person's file (A-M5, C1 of the
	// 1.12.0 review): line 2 does not hold our stanza's start.
	rest := prefix[line2Start:]
	if !bytes.HasPrefix(rest, []byte(stanzaStart)) {
		if len(rest) < len(stanzaStart) && bytes.HasPrefix([]byte(stanzaStart), rest) && int64(len(prefix)) < size {
			return Kind{Class: Damaged}
		}
		return Kind{Class: Plain}
	}
	// 3. Our stanza, well formed, alone, with lines of the right length.
	if len(prefix) < PayloadStart {
		return Kind{Class: Damaged}
	}
	line2 := prefix[line2Start : line3Start-1]
	if prefix[line3Start-1] != '\n' || prefix[line4Start-1] != '\n' || prefix[HeaderSize-1] != '\n' ||
		!bytes.HasPrefix(prefix[line4Start:], []byte("--- ")) {
		return Kind{Class: Damaged}
	}
	fields := bytes.Split(line2, []byte(" "))
	if len(fields) != 5 {
		return Kind{Class: Damaged}
	}
	id, salt, ok := parseArgs([]string{string(fields[2]), string(fields[3]), string(fields[4])})
	if !ok {
		return Kind{Class: Damaged}
	}
	body, err := b64.Strict().DecodeString(string(prefix[line3Start : line4Start-1]))
	if err != nil || len(body) != fileKeySize+tagSize {
		return Kind{Class: Damaged}
	}
	mac, err := b64.Strict().DecodeString(string(prefix[macStart : HeaderSize-1]))
	if err != nil || len(mac) != 32 {
		return Kind{Class: Damaged}
	}
	// 4. A size no plain size gives.
	if _, err := PlainSize(size); err != nil {
		return Kind{Class: Damaged}
	}
	// 5. The ring cannot say.
	if ring.locked() {
		return Kind{Class: Locked, KeyID: id}
	}
	// 6. A key the ring does not have.
	k, ok := ring.key(id)
	if !ok {
		return Kind{Class: UnknownKey, KeyID: id}
	}
	// 7. The envelope and the MAC.
	fileKey, err := unwrapFileKey(k, salt, body)
	if err != nil {
		return Kind{Class: Damaged}
	}
	if !hmac.Equal(headerMAC(fileKey, prefix[:macStart-1]), mac) {
		return Kind{Class: Damaged}
	}
	// 8.
	return Kind{Class: Ours, KeyID: id}
}
