package storage

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
)

// cryptVault answers Get from a map, or ErrLocked.
type cryptVault struct {
	locked bool
	vals   map[string]string
}

func (v cryptVault) Get(_ context.Context, name string) (secrets.Value, error) {
	if v.locked {
		return secrets.Value{}, secrets.ErrLocked
	}
	s, ok := v.vals[name]
	if !ok {
		return secrets.Value{}, secrets.ErrNotFound
	}
	return secrets.NewValue(s), nil
}

func testKey() ([]byte, string) {
	k := make([]byte, 32)
	for i := range k {
		k[i] = byte(0x40 + i)
	}
	return k, filecrypt.KeyID(k)
}

// R2: a Crypt never prints a key, whatever the verb.
func TestCryptNoKeyInFormat(t *testing.T) {
	key, id := testKey()
	ring, err := filecrypt.NewKeyring(map[string][]byte{id: key})
	if err != nil {
		t.Fatal(err)
	}
	c := NewCrypt()
	c.SetState(filecrypt.StateOn)
	c.SetRing(ring)
	var out bytes.Buffer
	slog.New(slog.NewTextHandler(&out, nil)).Info("crypt", "crypt", c)
	slog.New(slog.NewJSONHandler(&out, nil)).Info("crypt", "crypt", c)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%q"} {
		out.WriteString(fmt.Sprintf(verb, c) + "\n" + fmt.Sprintf(verb, []any{c}) + "\n")
	}
	s := out.String()
	if !strings.Contains(s, id) || !strings.Contains(s, "state: on") {
		t.Fatalf("the state and the id are not shown:\n%s", s)
	}
	for _, secret := range []string{fmt.Sprintf("%x", key), base64.StdEncoding.EncodeToString(key),
		base64.RawStdEncoding.EncodeToString(key), fmt.Sprintf("%v", key), string(key)} {
		if strings.Contains(s, secret) {
			t.Fatalf("key material in:\n%s", s)
		}
	}
	c.SetRing(nil)
	if got := fmt.Sprint(c); !strings.Contains(got, "locked") {
		t.Fatalf("a locked ring: %s", got)
	}
}

// Load: the state of the database, and the ring by what the vault says.
func TestCryptLoad(t *testing.T) {
	ctx := t.Context()
	d, err := db.Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if _, err := db.Migrate(ctx, d, t.TempDir(), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	q := store.New(d)
	key, id := testKey()
	vault := cryptVault{vals: map[string]string{"files.key." + id: base64.StdEncoding.EncodeToString(key)}}

	c := NewCrypt()
	if c.State() != filecrypt.StateOff || c.Ring() != nil {
		t.Fatalf("NewCrypt: %v", c)
	}
	if err := c.Load(ctx, q, vault); err != nil || c.State() != filecrypt.StateOff {
		t.Fatalf("Load off: %v, %v", err, c)
	}
	if _, ok := c.Ring().Current(); ok || c.Ring() == nil {
		t.Fatalf("off without a key: an open ring with no key, got %v", c)
	}
	if _, err := q.SetFilesCryptKey(ctx, store.SetFilesCryptKeyParams{KeyID: id, Now: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.StartFilesCryptPass(ctx, store.StartFilesCryptPassParams{To: "encrypting", Now: 2, From: "off"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Load(ctx, q, vault); err != nil || c.State() != filecrypt.StateEncrypting {
		t.Fatalf("Load encrypting: %v, %v", err, c)
	}
	if cur, ok := c.Ring().Current(); !ok || cur != id {
		t.Fatalf("the key of key_id: %q, %v", cur, ok)
	}
	// A locked vault: the state still comes from the database, the ring locks.
	if err := c.Load(ctx, q, cryptVault{locked: true}); err != nil || c.Ring() != nil || c.State() != filecrypt.StateEncrypting {
		t.Fatalf("locked vault: %v, %v", err, c)
	}
	// A missing or bad key: an error, and the ring locked.
	for _, v := range []cryptVault{{vals: map[string]string{}}, {vals: map[string]string{"files.key." + id: "not base64!"}},
		{vals: map[string]string{"files.key." + id: base64.StdEncoding.EncodeToString(key[:31])}}} {
		open, _ := filecrypt.NewKeyring(nil)
		c.SetRing(open)
		if err := c.Load(ctx, q, v); err == nil || c.Ring() != nil {
			t.Fatalf("bad key: %v, %v", err, c)
		} else if strings.Contains(err.Error(), base64.StdEncoding.EncodeToString(key[:31])) {
			t.Fatalf("the error shows the key: %v", err)
		}
	}
}
