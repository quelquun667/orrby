package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestOldStorageEncryptedNoted: the start of a move notes (setting
// storage.old.encrypted_move) whether its source is an S3 bucket in state
// on, and OldStorage.encrypted reads that note for that move only. A
// source in the clear, local, or in a pass shows as in the clear: the web
// then says the old storage keeps copies in the clear (V2).
func TestOldStorageEncryptedNoted(t *testing.T) {
	e, _, _, _ := newMoveEnv(t)
	ctx := t.Context()
	crypt := e.srv.factory.Crypt()
	s3Move := func(id int64) store.StorageMove { return store.StorageMove{ID: id, SourceKind: storage.KindS3} }
	local := store.StorageMove{ID: 9, SourceKind: storage.KindLocal}
	for _, c := range []struct {
		name      string
		state     filecrypt.State
		noted     store.StorageMove
		asked     store.StorageMove
		encrypted bool
	}{
		{"S3 source in state on", filecrypt.StateOn, s3Move(7), s3Move(7), true},
		{"another move than the noted one", filecrypt.StateOn, s3Move(7), s3Move(8), false},
		{"local source in state on", filecrypt.StateOn, local, local, false},
		{"S3 source in state off", filecrypt.StateOff, s3Move(10), s3Move(10), false},
		{"S3 source while encrypting", filecrypt.StateEncrypting, s3Move(11), s3Move(11), false},
		{"S3 source while decrypting", filecrypt.StateDecrypting, s3Move(12), s3Move(12), false},
	} {
		crypt.SetState(c.state)
		e.srv.noteOldEncrypted(ctx, c.noted)
		if got := e.srv.oldEncrypted(ctx, c.asked); got != c.encrypted {
			t.Errorf("%s: encrypted = %v, want %v", c.name, got, c.encrypted)
		}
	}
	// A later move from a bucket in the clear takes the note away from the
	// earlier encrypted one.
	crypt.SetState(filecrypt.StateOn)
	e.srv.noteOldEncrypted(ctx, s3Move(20))
	crypt.SetState(filecrypt.StateOff)
	e.srv.noteOldEncrypted(ctx, s3Move(21))
	if e.srv.oldEncrypted(ctx, s3Move(20)) || e.srv.oldEncrypted(ctx, s3Move(21)) {
		t.Error("the note of an earlier move outlived a later one")
	}
	if v, err := e.srv.setting(ctx, "storage.old.encrypted_move", "unset"); err != nil || v != "" {
		t.Errorf("setting = %q, %v, want empty", v, err)
	}
	b, err := json.Marshal(oldStorageJSON{Encrypted: true})
	if err != nil || !strings.Contains(string(b), `"encrypted":true`) {
		t.Errorf("OldStorage JSON = %s, %v", b, err)
	}
}
