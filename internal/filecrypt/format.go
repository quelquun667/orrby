// Package filecrypt is the format of the encrypted objects of the managed
// storage (1.12.0): an age v1 file with one "orrby-files" stanza, written
// and read by this package chunk by chunk so that an object can be sealed
// and opened at any offset. age itself stays the reference: every object
// this package writes is read by age.Decrypt with Identity, and every file
// age.Encrypt writes to Recipient is read by Open.
//
// The package only imports the standard library, filippo.io/age and
// golang.org/x/crypto: no database, no network, no storage.
package filecrypt

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

// The sizes of the format (fixed: the header has one stanza of fixed
// length).
const (
	HeaderSize      = 171
	PayloadStart    = 187   // HeaderSize + 16
	ChunkSize       = 65536 // plain bytes per chunk
	SealedChunkSize = 65552 // ChunkSize + 16
	FirstWindow     = 65739 // PayloadStart + SealedChunkSize
)

// ErrImpossibleSize: no plain size gives this encrypted size.
var ErrImpossibleSize = errors.New("filecrypt: not the size of an encrypted object")

// The errors of a read.
var (
	ErrDamaged    = errors.New("filecrypt: the object is damaged")       // 500 file_damaged
	ErrUnknownKey = errors.New("filecrypt: the object's key is unknown") // 500 files_key_unknown
	ErrKeyLocked  = errors.New("filecrypt: the files key is locked")     // 503 files_key_locked
	ErrNotOurs    = errors.New("filecrypt: not an encrypted object")     // 500 file_damaged (plain in state on)
)

const (
	tagSize       = 16 // Poly1305
	fileKeySize   = 16 // age's file key
	saltSize      = 16
	nonceSize     = 16 // the payload nonce
	filesKeySize  = 32
	stanzaType    = "orrby-files"
	stanzaVersion = "1"
	wrapInfo      = "orrby-files wrap"
	ageIntro      = "age-encryption.org/v1\n"
	stanzaStart   = "-> " + stanzaType + " "
	// Offsets of the header's lines.
	line2Start = len(ageIntro)   // 22
	line3Start = line2Start + 57 // 79
	line4Start = line3Start + 44 // 123
	macStart   = line4Start + 4  // 127: after "--- "
)

var b64 = base64.RawStdEncoding

// EncSize is the size of the object that seals plain bytes:
// PayloadStart + plain + 16 × max(1, ⌈plain / ChunkSize⌉); -1 for plain < 0.
func EncSize(plain int64) int64 {
	if plain < 0 {
		return -1
	}
	return PayloadStart + plain + tagSize*chunkCount(plain)
}

// chunkCount is the number of chunks of a plain size (an empty plain text
// is one empty chunk).
func chunkCount(plain int64) int64 {
	return max(1, (plain+ChunkSize-1)/ChunkSize)
}

// PlainSize is EncSize's inverse; ErrImpossibleSize for a size no plain
// size gives.
func PlainSize(enc int64) (int64, error) {
	if enc < EncSize(0) {
		return 0, ErrImpossibleSize
	}
	payload := enc - PayloadStart
	full, rest := payload/SealedChunkSize, payload%SealedChunkSize
	switch {
	case rest == 0:
		return full * ChunkSize, nil
	case rest < tagSize, rest == tagSize && full > 0:
		// A last chunk with no plain byte only exists alone (empty file).
		return 0, ErrImpossibleSize
	}
	return full*ChunkSize + rest - tagSize, nil
}

// Span says where to read for plain offset off (>= 0): the chunk, the
// offset of its first sealed byte, and how many plain bytes of it to skip.
func Span(off int64) (chunk, encOffset, skip int64) {
	chunk = off / ChunkSize
	return chunk, PayloadStart + chunk*SealedChunkSize, off - chunk*ChunkSize
}

// sealedLen is the sealed length of chunk i of a plain size.
func sealedLen(plain, i int64) int64 {
	n := plain - i*ChunkSize
	return min(n, ChunkSize) + tagSize
}

// chunkNonce is age's STREAM nonce: the chunk number on 11 bytes, big
// endian, then the last-chunk flag.
func chunkNonce(n *[chacha20poly1305.NonceSize]byte, i int64, last bool) {
	*n = [chacha20poly1305.NonceSize]byte{}
	binary.BigEndian.PutUint64(n[3:11], uint64(i)) //nolint:gosec // a chunk number, never negative
	if last {
		n[11] = 1
	}
}

// hkdf32 derives 32 bytes by HKDF-SHA-256.
func hkdf32(ikm, salt []byte, info string) []byte {
	out := make([]byte, 32)
	if _, err := io.ReadFull(hkdf.New(sha256.New, ikm, salt, []byte(info)), out); err != nil {
		panic("filecrypt: hkdf: " + err.Error())
	}
	return out
}

// wrapKey is the key that seals the file key of one object: the files key
// and the object's random salt.
func wrapKey(filesKey, salt []byte) []byte {
	return hkdf32(filesKey, salt, wrapInfo)
}

// headerMAC is age v1's MAC: HMAC-SHA-256 under HKDF(file key, "header")
// of the header up to "---".
func headerMAC(fileKey, upToDashes []byte) []byte {
	h := hmac.New(sha256.New, hkdf32(fileKey, nil, "header"))
	h.Write(upToDashes)
	return h.Sum(nil)
}

// payloadKey is age's payload key.
func payloadKey(fileKey, nonce []byte) []byte {
	return hkdf32(fileKey, nonce, "payload")
}

// buildHeader writes the 171-byte header of one object.
func buildHeader(id string, filesKey, fileKey, salt []byte) ([]byte, error) {
	aead, err := chacha20poly1305.New(wrapKey(filesKey, salt))
	if err != nil {
		return nil, err
	}
	body := aead.Seal(nil, make([]byte, chacha20poly1305.NonceSize), fileKey, nil)
	h := make([]byte, 0, HeaderSize)
	h = append(h, ageIntro...)
	h = append(h, stanzaStart...)
	h = append(h, stanzaVersion+" "+id+" "...)
	h = append(h, b64.EncodeToString(salt)...)
	h = append(h, '\n')
	h = append(h, b64.EncodeToString(body)...)
	h = append(h, "\n---"...)
	mac := headerMAC(fileKey, h)
	h = append(h, ' ')
	h = append(h, b64.EncodeToString(mac)...)
	h = append(h, '\n')
	if len(h) != HeaderSize {
		return nil, errors.New("filecrypt: header of the wrong length")
	}
	return h, nil
}
