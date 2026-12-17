package filecrypt

import (
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"golang.org/x/crypto/chacha20poly1305"
)

// cryptoRand is the source of the salts of Recipient.
var cryptoRand io.Reader = rand.Reader

// Sealer writes new objects under the ring's current key.
type Sealer struct {
	ring *Keyring
	id   string
	key  []byte
	// rand is read, for each object, in this order: the file key (16
	// bytes), the salt (16), the payload nonce (16). Tests replace it.
	rand io.Reader
}

// NewSealer seals under the ring's current key; ErrKeyLocked without one.
func NewSealer(ring *Keyring) (*Sealer, error) {
	id, ok := ring.Current()
	if !ok {
		return nil, ErrKeyLocked
	}
	k, _ := ring.key(id)
	return &Sealer{ring: ring, id: id, key: k, rand: rand.Reader}, nil
}

func (s Sealer) describe() string { return "filecrypt.Sealer{id: " + s.id + "}" }

// String, GoString, Format and LogValue never show a key (R2), by value
// or by pointer.
func (s Sealer) String() string             { return s.describe() }
func (s Sealer) GoString() string           { return s.describe() }
func (s Sealer) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(s.describe())) }
func (s Sealer) LogValue() slog.Value       { return slog.StringValue(s.describe()) }

// object is what one new object needs: its header and payload nonce, and
// the payload cipher.
type object struct {
	head []byte // header + nonce: PayloadStart bytes
	aead cipher.AEAD
}

func (s *Sealer) newObject() (*object, error) {
	var buf [fileKeySize + saltSize + nonceSize]byte
	if _, err := io.ReadFull(s.rand, buf[:]); err != nil {
		return nil, fmt.Errorf("filecrypt: random bytes: %w", err)
	}
	fileKey, salt, nonce := buf[:16], buf[16:32], buf[32:48]
	h, err := buildHeader(s.id, s.key, fileKey, salt)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.New(payloadKey(fileKey, nonce))
	if err != nil {
		return nil, err
	}
	return &object{head: append(h, nonce...), aead: aead}, nil
}

// Reader seals src front to back (a stream of unknown length).
func (s *Sealer) Reader(src io.Reader) io.Reader {
	return &sealReader{s: s, src: src}
}

type sealReader struct {
	s     *Sealer
	src   io.Reader
	obj   *object
	err   error
	out   []byte // sealed bytes not yet given out
	in    []byte // plain bytes read ahead: up to ChunkSize + 1
	chunk int64
	done  bool
	nonce [chacha20poly1305.NonceSize]byte
}

func (r *sealReader) Read(p []byte) (int, error) {
	for len(r.out) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		if r.done {
			return 0, io.EOF
		}
		r.err = r.fill()
	}
	n := copy(p, r.out)
	r.out = r.out[n:]
	return n, nil
}

// fill seals the next chunk; the first call gives the header out first.
func (r *sealReader) fill() error {
	if r.obj == nil {
		obj, err := r.s.newObject()
		if err != nil {
			return err
		}
		r.obj = obj
		r.in = make([]byte, 0, ChunkSize+1)
		r.out = obj.head
		return nil
	}
	// Read until ChunkSize + 1 bytes are held, or the source ends: one byte
	// more than a chunk says the chunk is not the last.
	for len(r.in) < ChunkSize+1 {
		n, err := r.src.Read(r.in[len(r.in) : ChunkSize+1])
		r.in = r.in[:len(r.in)+n]
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	last := len(r.in) <= ChunkSize
	plain := r.in[:min(len(r.in), ChunkSize)]
	chunkNonce(&r.nonce, r.chunk, last)
	sealed := r.obj.aead.Seal(make([]byte, 0, len(plain)+tagSize), r.nonce[:], plain, nil)
	r.chunk++
	if last {
		r.done = true
		r.in = r.in[:0]
	} else {
		r.in = append(r.in[:0], r.in[ChunkSize])
	}
	r.out = sealed
	return nil
}

// ReaderAt seals src of plainSize bytes; Size() = EncSize(plainSize); safe
// for concurrent ReadAt (minio-go reads parts in parallel). Only for a
// source that no longer changes: a chunk read twice must be the same.
func (s *Sealer) ReaderAt(src io.ReaderAt, plainSize int64) interface {
	io.ReaderAt
	Size() int64
} {
	obj, err := s.newObject()
	return &sealReaderAt{obj: obj, err: err, src: src, plain: plainSize}
}

type sealReaderAt struct {
	obj   *object
	err   error
	src   io.ReaderAt
	plain int64
}

func (r *sealReaderAt) Size() int64 { return EncSize(r.plain) }

func (r *sealReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	if off < 0 {
		return 0, errors.New("filecrypt: negative offset")
	}
	size := r.Size()
	n := 0
	var plain, sealed []byte
	var nonce [chacha20poly1305.NonceSize]byte
	for n < len(p) && off < size {
		if off < PayloadStart {
			c := copy(p[n:], r.obj.head[off:])
			n += c
			off += int64(c)
			continue
		}
		i := (off - PayloadStart) / SealedChunkSize
		start := PayloadStart + i*SealedChunkSize
		pl := sealedLen(r.plain, i) - tagSize
		if plain == nil {
			plain = make([]byte, ChunkSize)
			sealed = make([]byte, 0, SealedChunkSize)
		}
		if pl > 0 {
			m, err := r.src.ReadAt(plain[:pl], i*ChunkSize)
			if int64(m) < pl {
				if err == nil || errors.Is(err, io.EOF) {
					err = errors.New("filecrypt: the source is shorter than its size")
				}
				return n, err
			}
		}
		chunkNonce(&nonce, i, i == chunkCount(r.plain)-1)
		sealed = r.obj.aead.Seal(sealed[:0], nonce[:], plain[:pl], nil)
		c := copy(p[n:], sealed[off-start:])
		n += c
		off += int64(c)
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
