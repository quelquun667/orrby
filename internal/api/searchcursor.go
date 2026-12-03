package api

// The cursor of GET /search is sealed: AES-GCM under a key made when the
// server starts, bound to the account and the folded query it was given
// for. A page cut short by the cost bound continues after the last
// candidate looked at, which may be a name the caller cannot reach; sealed,
// the cursor shows no tier and no row number of it, and cannot be made up,
// moved to another account or another query. The key lives in memory: a
// cursor does not survive a restart (the search just starts over).

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"strconv"
	"sync"
)

type searchCursorSealer struct {
	once sync.Once
	aead cipher.AEAD
}

func (c *searchCursorSealer) gcm() cipher.AEAD {
	c.once.Do(func() {
		key := make([]byte, 32)
		_, _ = rand.Read(key) // never fails (crypto/rand)
		block, _ := aes.NewCipher(key)
		c.aead, _ = cipher.NewGCM(block) // a 32-byte key and the standard nonce: no error
	})
	return c.aead
}

// searchCursorAAD binds a cursor to its account and its folded query.
func searchCursorAAD(userID int64, fq string) []byte {
	return []byte(strconv.FormatInt(userID, 10) + "\x00" + fq)
}

func (c *searchCursorSealer) seal(p searchPos, userID int64, fq string) string {
	g := c.gcm()
	nonce := make([]byte, g.NonceSize())
	_, _ = rand.Read(nonce)
	return base64.RawURLEncoding.EncodeToString(g.Seal(nonce, nonce, []byte(p.String()), searchCursorAAD(userID, fq)))
}

// open returns the position of a sealed cursor; "" is the start.
func (c *searchCursorSealer) open(s string, userID int64, fq string) (searchPos, bool) {
	if s == "" {
		return searchPos{}, true
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	g := c.gcm()
	if err != nil || len(raw) < g.NonceSize() {
		return searchPos{}, false
	}
	plain, err := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], searchCursorAAD(userID, fq))
	if err != nil {
		return searchPos{}, false
	}
	return parseSearchCursor(string(plain))
}
