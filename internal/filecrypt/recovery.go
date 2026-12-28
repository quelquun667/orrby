package filecrypt

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"errors"
	"strings"
	"time"
)

// The errors of DecodeRecovery.
var (
	ErrRecoveryFormat   = errors.New("filecrypt: not a recovery key")
	ErrRecoveryChecksum = errors.New("filecrypt: the recovery key is mistyped (checksum)")
)

const (
	recoveryPrefix = "ORRBY-FILES-KEY-"
	recoveryTag    = recoveryPrefix + "1-"
	recoveryChars  = 58 // base32 of 36 bytes, no padding
)

var recoveryB32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func recoverySum(key []byte) []byte {
	h := sha256.New()
	h.Write([]byte("orrby-files-key\x00"))
	h.Write(key)
	return h.Sum(nil)[:4]
}

// EncodeRecovery writes a files key as a recovery key:
// ORRBY-FILES-KEY-1- then the base32 (RFC 4648, capitals, no padding) of
// key ‖ checksum, in groups of 4 joined by "-".
func EncodeRecovery(key []byte) string {
	raw := recoveryB32.EncodeToString(append(append([]byte(nil), key...), recoverySum(key)...))
	var b strings.Builder
	b.WriteString(recoveryTag)
	for i := 0; i < len(raw); i += 4 {
		if i > 0 {
			b.WriteByte('-')
		}
		b.WriteString(raw[i:min(i+4, len(raw))])
	}
	return b.String()
}

// DecodeRecovery reads a recovery key from a text (a recovery file
// whole, or the key alone): the first line that starts with
// ORRBY-FILES-KEY- (any case; lines starting with # are skipped), and the
// lines after it up to a blank line. Case, spaces, line breaks and "-"
// after the prefix do not count. ErrRecoveryFormat, ErrRecoveryChecksum.
func DecodeRecovery(text string) ([]byte, error) {
	var body strings.Builder
	found := false
scan:
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "#"):
			continue
		case !found:
			up := strings.ToUpper(line)
			if !strings.HasPrefix(up, recoveryPrefix) {
				continue
			}
			if !strings.HasPrefix(up, recoveryTag) {
				return nil, ErrRecoveryFormat // another version
			}
			found = true
			body.WriteString(up[len(recoveryTag):])
		case line == "":
			break scan
		default:
			body.WriteString(strings.ToUpper(line))
		}
	}
	if !found {
		return nil, ErrRecoveryFormat
	}
	norm := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '-':
			return -1
		}
		return r
	}, body.String())
	if len(norm) != recoveryChars {
		return nil, ErrRecoveryFormat
	}
	raw, err := recoveryB32.DecodeString(norm)
	if err != nil || len(raw) != filesKeySize+4 {
		return nil, ErrRecoveryFormat
	}
	// The last character carries 2 bits the decoder does not check: the
	// bytes read must give back the very same text.
	if recoveryB32.EncodeToString(raw) != norm {
		return nil, ErrRecoveryFormat
	}
	key, sum := raw[:filesKeySize], raw[filesKeySize:]
	if subtle.ConstantTimeCompare(recoverySum(key), sum) != 1 {
		return nil, ErrRecoveryChecksum
	}
	return bytes.Clone(key), nil
}

// RecoveryFile is the recovery file of a files key: its name
// (orrby-files-key-<YYYY-MM-DD>.txt) and its text. The date is now's day in
// now's location: the callers pass now in the server's time zone.
func RecoveryFile(key []byte, now time.Time) (name string, body []byte) {
	day := now.Format("2006-01-02")
	text := "# Orrby files key (recovery key)\n" +
		"# Key id: " + KeyID(key) + "\n" +
		"# Made: " + day + "\n" +
		"#\n" +
		"# Keep this file away from the Orrby server. Without it or secret.key,\n" +
		"# the encrypted files cannot be read. To use it:\n" +
		"#   orrby files-key import --in <this file>\n" +
		"#   orrby files-key decrypt --key <this file> --in <object> --out <file>\n" +
		"\n" +
		EncodeRecovery(key) + "\n"
	return "orrby-files-key-" + day + ".txt", []byte(text)
}
