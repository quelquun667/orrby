package api

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestFilesKeyResetNeverPrintsTheKey (C6 of the 1.12.0 review): every
// form of a filesKeyReset, fmt's verbs and slog, says what it holds and
// never the key, in any encoding.
func TestFilesKeyResetNeverPrintsTheKey(t *testing.T) {
	key := bytes.Repeat([]byte{0x5a, 0xc3}, 16)
	id := filecrypt.KeyID(key)
	ring, err := filecrypt.NewKeyring(map[string][]byte{id: key})
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(key)
	j := filesKeyReset{keep: map[string]secrets.Value{filesKeySecret(id): secrets.NewValue(b64)}, ring: ring}
	var logged bytes.Buffer
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("reset", "j", j)
	forms := []string{logged.String()}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%X", "%q", "%d"} {
		forms = append(forms, fmt.Sprintf(verb, j), fmt.Sprintf(verb, &j))
	}
	for _, s := range forms {
		for _, secret := range []string{b64, fmt.Sprintf("%x", key), fmt.Sprintf("%X", key), string(key), filecrypt.EncodeRecovery(key)} {
			if strings.Contains(s, secret) {
				t.Fatalf("%q shows the key", s)
			}
		}
		if !strings.Contains(s, "filesKeyReset{keep: 1 key(s), ring: true, forget: false}") {
			t.Errorf("printed as %q", s)
		}
	}
}

// TestMakeFilesKeyLeavesNoOrphan (C5 of the 1.12.0 review): a files key
// whose key_id cannot be written (a state other than off) leaves no
// secret behind in the vault.
func TestMakeFilesKeyLeavesNoOrphan(t *testing.T) {
	e, _ := newCryptEnv(t, storage.KindS3, nil)
	ctx := t.Context()
	e.exec(`UPDATE files_crypt SET key_id = '0123456789abcdef', state = 'encrypting'`)
	if _, err := e.srv.makeFilesKey(ctx); err == nil {
		t.Fatal("a files key made in state encrypting")
	}
	if n, err := e.srv.secrets.DeletePrefix(ctx, "files.key."); err != nil || n != 0 {
		t.Fatalf("files keys left in the vault: %d, %v", n, err)
	}
}
