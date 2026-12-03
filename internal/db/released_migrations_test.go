package db

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A migration a release has run on someone's database never changes: that
// database will not run it again, so the change would reach only new
// installations, and the two would differ (docs/compatibility.md). A change
// goes into a new migration.
//
// testdata/migrations.sha256 holds the SHA-256 of every migration file of
// the core and of the shipped addons, in the format of sha256sum, with
// paths from the root of the repository (sha256sum -c works from there).
// TestMigrationsNeverChange fails when a listed file changed or is gone, and
// when a migration is not listed yet: -update lists the new ones, and never
// rewrites a line already there.
var updateMigrationSums = flag.Bool("update", false, "add the new migrations to testdata/migrations.sha256 (TestMigrationsNeverChange)")

const migrationSums = "testdata/migrations.sha256"

// repoRoot is the root of the repository, seen from this package.
const repoRoot = "../.."

// migrationFiles returns the SHA-256 of every migration file of the core
// and of the shipped addons (internal/addons/<id>/migrations), by path from
// the root of the repository. The test addons of internal/addon/addontest
// are never shipped.
func migrationFiles(root string) (map[string]string, error) {
	var paths []string
	for _, pattern := range []string{"internal/db/migrations/*.sql", "internal/addons/*/migrations/*.sql"} {
		found, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return nil, err
		}
		paths = append(paths, found...)
	}
	sums := make(map[string]string, len(paths))
	for _, p := range paths {
		b, err := os.ReadFile(p) //nolint:gosec // G304: files of the repository
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(b)
		sums[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
	}
	return sums, nil
}

// readMigrationSums reads a sha256sum file: path -> digest.
func readMigrationSums(text string) (map[string]string, error) {
	sums := map[string]string{}
	for i, line := range strings.Split(text, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		sum, path, ok := strings.Cut(line, "  ")
		if !ok || len(sum) != 64 || path == "" {
			return nil, fmt.Errorf("%s:%d: want \"<sha256>  <path>\", got %q", migrationSums, i+1, line)
		}
		if _, dup := sums[path]; dup {
			return nil, fmt.Errorf("%s:%d: %s listed twice", migrationSums, i+1, path)
		}
		sums[path] = sum
	}
	return sums, nil
}

// migrationSumProblems compares the files with the recorded digests: a
// listed file changed or gone, and the files not listed yet.
func migrationSumProblems(recorded, files map[string]string) (changed, unlisted []string) {
	for path, want := range recorded {
		got, ok := files[path]
		switch {
		case !ok:
			changed = append(changed, path+": gone. A released migration is never removed: goose would find the database ahead of the files")
		case got != want:
			changed = append(changed, path+": changed (sha256 "+got+", recorded "+want+")")
		}
	}
	for path := range files {
		if _, ok := recorded[path]; !ok {
			unlisted = append(unlisted, path)
		}
	}
	sort.Strings(changed)
	sort.Strings(unlisted)
	return changed, unlisted
}

func TestMigrationsNeverChange(t *testing.T) {
	files, err := migrationFiles(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(migrationSums)
	if err != nil && (!os.IsNotExist(err) || !*updateMigrationSums) {
		t.Fatal(err)
	}
	recorded, err := readMigrationSums(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	changed, unlisted := migrationSumProblems(recorded, files)
	for _, msg := range changed {
		t.Errorf("%s. A migration never changes once merged: put the change in a new migration "+
			"(docs/compatibility.md). Only a migration that no release has shipped yet "+
			"(git tag --contains <its first commit> prints nothing) may be fixed, and its line in %s "+
			"then changed by hand.", msg, migrationSums)
	}
	if len(unlisted) == 0 {
		return
	}
	if !*updateMigrationSums {
		t.Errorf("%d migration(s) not in %s: run go test ./internal/db -run TestMigrationsNeverChange -update, "+
			"and commit the file with the migration.\n  %s", len(unlisted), migrationSums, strings.Join(unlisted, "\n  "))
		return
	}
	out := string(raw)
	if out == "" {
		out = "# SHA-256 of every migration merged (docs/compatibility.md). Never edit a line: add a migration.\n"
	}
	for _, path := range unlisted {
		out += files[path] + "  " + path + "\n"
	}
	if err := os.WriteFile(migrationSums, []byte(out), 0o600); err != nil { //nolint:gosec // G703: a constant path of the repository
		t.Fatal(err)
	}
	t.Logf("added %d migration(s) to %s", len(unlisted), migrationSums)
}

func TestMigrationSumProblems(t *testing.T) {
	recorded := map[string]string{"a.sql": "1", "b.sql": "2", "c.sql": "3"}
	files := map[string]string{"a.sql": "1", "b.sql": "9", "d.sql": "4"}
	changed, unlisted := migrationSumProblems(recorded, files)
	if len(changed) != 2 || !strings.HasPrefix(changed[0], "b.sql: changed") || !strings.HasPrefix(changed[1], "c.sql: gone") {
		t.Errorf("changed = %q, want b.sql changed and c.sql gone", changed)
	}
	if len(unlisted) != 1 || unlisted[0] != "d.sql" {
		t.Errorf("unlisted = %q, want [d.sql]", unlisted)
	}
}

// The core's files are the ones the binary embeds.
func TestMigrationFilesCoverTheEmbeddedOnes(t *testing.T) {
	files, err := migrationFiles(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	err = fs.WalkDir(embedded(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if _, ok := files["internal/db/migrations/"+path]; !ok {
			t.Errorf("embedded migration %s is not read by migrationFiles", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("migrationFiles found nothing")
	}
}
