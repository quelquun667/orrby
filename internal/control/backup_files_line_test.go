package control

import (
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// orrby backup check says what becomes of the files' encryption (V5), in
// both languages; the sentences are written out here.
//
//nolint:misspell // French messages
func TestBackupCheckFilesLine(t *testing.T) {
	s3 := func(state string) serverbackup.Manifest {
		m := serverbackup.Manifest{FilesCrypt: state}
		m.Storage.Kind = storage.KindS3
		return m
	}
	for _, c := range []struct {
		m      serverbackup.Manifest
		en, fr string
	}{
		{s3(""), "", ""},
		{s3("off"), "", ""},
		{s3("on"), "Files will be encrypted in the bucket after the restore.",
			"Les fichiers seront chiffrés dans le compartiment après la restauration."},
		{s3("encrypting"), "Files will be encrypted in the bucket after the restore.",
			"Les fichiers seront chiffrés dans le compartiment après la restauration."},
	} {
		if got := filesLineText("en", c.m); got != c.en {
			t.Errorf("%q en: %q, want %q", c.m.FilesCrypt, got, c.en)
		}
		if got := filesLineText("fr", c.m); got != c.fr {
			t.Errorf("%q fr: %q, want %q", c.m.FilesCrypt, got, c.fr)
		}
	}
	local := serverbackup.Manifest{FilesCrypt: "on"}
	local.Storage.Kind = storage.KindLocal
	if got := filesLineText("fr", local); got != "Les fichiers seront rangés en clair sur le disque de ce serveur." {
		t.Errorf("to a local disk: %q", got)
	}
	// Every line FilesLine can give has its text in both languages.
	for line, key := range filesLineKeys {
		for _, lang := range []string{"en", "fr"} {
			if backupMessages[lang][key] == "" {
				t.Errorf("%s: no text for %q", lang, line)
			}
		}
		if backupMessages["en"][key] != line {
			t.Errorf("en %s = %q, want FilesLine's %q", key, backupMessages["en"][key], line)
		}
	}
	if !strings.Contains(backupMessages["fr"]["files_clear_before"], " :") {
		t.Error("French: a no-break space before the colon")
	}
}
