package filecrypt

import (
	"context"
	"crypto/cipher"
	"errors"
	"io"

	"filippo.io/age"
	"golang.org/x/crypto/chacha20poly1305"
)

// Fetch returns a reader of the sealed bytes of an object from off to its
// end (S3: one ranged GET).
type Fetch func(ctx context.Context, off int64) (io.ReadCloser, error)

// Reader reads the plain text of an object it can seek in. Two buffers,
// made at Open, serve its whole life: no allocation per Read.
type Reader struct {
	ctx    context.Context
	fetch  Fetch
	aead   cipher.AEAD
	plain  int64 // plain size
	last   int64 // the last chunk's number
	pos    int64 // plain position
	cur    int64 // the chunk held in buf; -1 none
	buf    []byte
	sealed []byte
	body   io.ReadCloser
	bodyAt int64 // the sealed offset body reads next
	nonce  [chacha20poly1305.NonceSize]byte
}

// Open checks an object's header (Classify must say Ours), opens its file
// key and authenticates its first chunk before it returns. first holds the
// object's first bytes as already read (up to FirstWindow); encSize is the
// size of the whole object.
func Open(ctx context.Context, first []byte, encSize int64, fetch Fetch, ring *Keyring) (*Reader, error) {
	switch k := Classify(first, encSize, ring); k.Class {
	case Ours:
	case Plain:
		return nil, ErrNotOurs
	case UnknownKey:
		return nil, ErrUnknownKey
	case Locked:
		return nil, ErrKeyLocked
	default:
		return nil, ErrDamaged
	}
	fileKey, err := age.DecryptHeader(first[:HeaderSize], Identity(ring))
	if err != nil {
		return nil, ErrDamaged
	}
	aead, err := chacha20poly1305.New(payloadKey(fileKey, first[HeaderSize:PayloadStart]))
	if err != nil {
		return nil, err
	}
	plain, _ := PlainSize(encSize) // checked by Classify
	r := &Reader{
		ctx: ctx, fetch: fetch, aead: aead, plain: plain,
		last: chunkCount(plain) - 1, cur: -1,
		buf: make([]byte, ChunkSize), sealed: make([]byte, SealedChunkSize),
	}
	// The first chunk, from the bytes already read when they hold it.
	n := sealedLen(plain, 0)
	if int64(len(first)) >= PayloadStart+n {
		if r.last == 0 && int64(len(first)) > PayloadStart+n {
			return nil, ErrDamaged // bytes after the last chunk
		}
		if err := r.openChunk(0, first[PayloadStart:PayloadStart+n]); err != nil {
			return nil, err
		}
		return r, nil
	}
	if err := r.load(0); err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

// Size is the plain size.
func (r *Reader) Size() int64 { return r.plain }

// openChunk authenticates chunk i into buf.
func (r *Reader) openChunk(i int64, sealed []byte) error {
	chunkNonce(&r.nonce, i, i == r.last)
	if _, err := r.aead.Open(r.buf[:0], r.nonce[:], sealed, nil); err != nil {
		r.cur = -1
		return ErrDamaged
	}
	r.cur = i
	return nil
}

// load reads chunk i from the object, fetching from its offset when the
// open body is elsewhere.
func (r *Reader) load(i int64) error {
	off := PayloadStart + i*SealedChunkSize
	if r.body == nil || r.bodyAt != off {
		if r.body != nil {
			_ = r.body.Close()
			r.body = nil
		}
		b, err := r.fetch(r.ctx, off)
		if err != nil {
			r.cur = -1
			return err
		}
		r.body, r.bodyAt = b, off
	}
	n := sealedLen(r.plain, i)
	m, err := io.ReadFull(r.body, r.sealed[:n])
	r.bodyAt += int64(m)
	if err != nil {
		r.cur = -1
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return ErrDamaged // the object ends before its last chunk
		}
		return err
	}
	if i == r.last {
		var one [1]byte
		if k, _ := r.body.Read(one[:]); k > 0 {
			r.cur = -1
			return ErrDamaged // bytes after the last chunk
		}
	}
	return r.openChunk(i, r.sealed[:n])
}

// Read reads plain bytes; ErrDamaged for a chunk that does not
// authenticate (none of its bytes are given out).
func (r *Reader) Read(p []byte) (int, error) {
	if r.pos >= r.plain {
		return 0, io.EOF
	}
	chunk, _, skip := Span(r.pos)
	if chunk != r.cur {
		if err := r.load(chunk); err != nil {
			return 0, err
		}
	}
	end := min(int64(ChunkSize), r.plain-chunk*ChunkSize)
	n := copy(p, r.buf[skip:end])
	r.pos += int64(n)
	return n, nil
}

// Seek moves the plain position; nothing is read until the next Read.
func (r *Reader) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = r.pos + offset
	case io.SeekEnd:
		abs = r.plain + offset
	default:
		return r.pos, errors.New("filecrypt: invalid whence")
	}
	if abs < 0 {
		return r.pos, errors.New("filecrypt: negative position")
	}
	r.pos = abs
	return abs, nil
}

// Close closes the open body, if any.
func (r *Reader) Close() error {
	if r.body == nil {
		return nil
	}
	err := r.body.Close()
	r.body = nil
	return err
}
