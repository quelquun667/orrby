package serverbackup

import (
	"bytes"
	"context"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestBackupCheckLines (V5): one line per case of the files' encryption.
func TestBackupCheckLines(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		archived string
		toLocal  bool
		current  filecrypt.State
		want     string
	}{
		{"", false, filecrypt.StateOn, FilesLineClearBefore}, // a manifest of 1.11.1
		{"off", false, filecrypt.StateEncrypting, FilesLineClearBefore},
		{"off", false, filecrypt.StateOff, FilesLineNone},
		{"off", false, "", FilesLineNone},
		{"off", true, filecrypt.StateOn, FilesLineNone},
		{"on", false, "", FilesLineEncryptedAfter},
		{"encrypting", false, filecrypt.StateOff, FilesLineEncryptedAfter},
		{"decrypting", false, "", FilesLineEncryptedAfter},
		{"on", true, "", FilesLineClearOnThisDisk},
		{"encrypting", true, filecrypt.StateOn, FilesLineClearOnThisDisk},
	} {
		if got := FilesLine(Manifest{FilesCrypt: c.archived}, c.toLocal, c.current); got != c.want {
			t.Errorf("%q to local %v on %q: %q, want %q", c.archived, c.toLocal, c.current, got, c.want)
		}
	}
	for _, line := range []string{FilesLineClearBefore, FilesLineEncryptedAfter, FilesLineClearOnThisDisk} {
		if line == "" {
			t.Error("an empty line")
		}
	}
}

// keeperStorage is a memStorage whose bucket refuses to keep anything, or
// whose Stat answers an error of the encryption.
type keeperStorage struct {
	*memStorage
	keep bool
}

func (k keeperStorage) KeepObject(context.Context, string) (bool, error) { return k.keep, nil }

// TestRestoreAsksTheKeeper (A-B1): an object of the archive's size is
// written again when the storage's keeper refuses it, and an error of the
// encryption from Stat writes it again instead of stopping the restore.
func TestRestoreAsksTheKeeper(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	archive, _, _ := s.backup()
	for name, mem := range map[string]func() *memStorage{
		"refused": newMem,
		"stat error": func() *memStorage {
			m := newMem()
			m.statErr = filecrypt.ErrUnknownKey
			return m
		},
	} {
		mem := mem()
		st := keeperStorage{memStorage: mem}
		target, _ := localTarget(t, s.schema)
		target.Storage = func(context.Context, string, []byte) (storage.Storage, error) { return st, nil }
		// Same sizes as the archive's: only the keeper or the error decide.
		for key := range s.objects {
			obj, err := s.st.Open(t.Context(), key)
			if err != nil {
				t.Fatal(err)
			}
			mem.objects[key] = make([]byte, obj.Info().Size)
			_ = obj.Close()
		}
		if _, _, err := Restore(t.Context(), bytes.NewReader(archive), testPassphrase, target, nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(mem.puts) != len(s.objects) {
			t.Errorf("%s: %d objects written again, want %d", name, len(mem.puts), len(s.objects))
		}
	}
}
