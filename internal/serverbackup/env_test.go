package serverbackup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/agecrypt"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/storage"
)

const testPassphrase = "correct horse battery"

func TestMain(m *testing.M) {
	restore := agecrypt.SetWorkFactorForTests(2)
	code := m.Run()
	restore()
	os.Exit(code)
}

// server is a data folder with a migrated database, a key and a local
// storage holding files, an old version, an addon's object and a thumbnail.
type server struct {
	t       *testing.T
	dir     string
	conn    *sql.DB
	st      *storage.Local
	key     []byte
	objects map[string]string // key -> SHA-256 of its content
	schema  int64
}

func newServer(t *testing.T) *server {
	t.Helper()
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	schema, err := db.Migrate(t.Context(), conn, filepath.Join(dir, "backups"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	st, err := storage.NewLocal(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	s := &server{t: t, dir: dir, conn: conn, st: st, key: []byte("c2VjcmV0IGtleSBvZiB0aGUgdGVzdCBzZXJ2ZXIgISEhIQ==\n"),
		objects: map[string]string{}, schema: schema}
	if err := os.WriteFile(filepath.Join(dir, "secret.key"), s.key, 0o600); err != nil {
		t.Fatal(err)
	}
	s.exec(`INSERT INTO users (id, username, password_hash, is_admin) VALUES (1, 'alex', 'x', 1)`)
	s.exec(`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 1)`)
	s.exec(`INSERT INTO spaces (id, name, type, root_path) VALUES (2, 'Photos', 'mounted', '/mnt/photos')`)
	s.exec(`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (1, 1, 0)`)
	s.exec(`INSERT INTO addons (id) VALUES ('notes')`)
	s.exec(`INSERT INTO addons (id, state) VALUES ('calendar', 'removed')`)
	s.exec(`INSERT INTO settings (key, value) VALUES ('storage_backend', 'local')`)

	file := s.put("first version of the report")
	node := uuid.NewString()
	s.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES (?, 1, 'report.txt', 0, ?, ?)`,
		node, len("first version of the report"), file)
	second := s.put("second version of the report, longer")
	s.exec(`UPDATE nodes SET object_key = ?, size = ? WHERE id = ?`, second, len("second version of the report, longer"), node)
	var kept int
	if err := conn.QueryRow(`SELECT count(*) FROM history_blobs WHERE object_key = ?`, file).Scan(&kept); err != nil || kept != 1 {
		t.Fatalf("the old version is not kept for the history: %d, %v", kept, err)
	}
	trashed := s.put("a file in the trash")
	s.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key, deleted_at) VALUES (?, 1, 'old.txt', 0, ?, ?, unixepoch())`,
		uuid.NewString(), len("a file in the trash"), trashed)
	sent := s.put("a file sent between two devices")
	s.exec(`INSERT INTO addon_blobs (addon_id, key, owner_id, object_key, size, sha256, created_at) VALUES ('devices', 'k1', 1, ?, ?, '', 0)`,
		sent, len("a file sent between two devices"))
	thumb := storage.ThumbPrefix + uuid.NewString()
	if _, err := st.Put(t.Context(), thumb, bytes.NewReader([]byte("jpeg bytes"))); err != nil {
		t.Fatal(err)
	}
	s.objects[thumb] = sum([]byte("jpeg bytes"))
	s.exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES (?, 256, ?)`, node, thumb)
	// A thumbnail of a mounted space is in the data folder, not the storage.
	s.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, rel_path) VALUES ('m1', 2, 'cat.jpg', 0, 5, 'cat.jpg')`)
	s.exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES ('m1', 256, ?)`, "mthumbs/"+uuid.NewString())
	// An object no row names (an orphan) is not in the backup.
	if _, err := st.Put(t.Context(), uuid.NewString(), bytes.NewReader([]byte("orphan"))); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *server) exec(query string, args ...any) {
	s.t.Helper()
	if _, err := s.conn.Exec(query, args...); err != nil {
		s.t.Fatalf("%s: %v", query, err)
	}
}

// put stores content under a new key and remembers it.
func (s *server) put(content string) string {
	s.t.Helper()
	key := uuid.NewString()
	if _, err := s.st.Put(s.t.Context(), key, bytes.NewReader([]byte(content))); err != nil {
		s.t.Fatal(err)
	}
	s.objects[key] = sum([]byte(content))
	return key
}

// snapshot copies the database.
func (s *server) snapshot() string {
	s.t.Helper()
	path, err := Snapshot(s.t.Context(), s.conn, filepath.Join(s.dir, "tmp"))
	if err != nil {
		s.t.Fatal(err)
	}
	return path
}

// backup writes a whole backup and returns it.
func (s *server) backup() ([]byte, Manifest, End) {
	s.t.Helper()
	var out bytes.Buffer
	m, e, err := Write(s.t.Context(), &out, testPassphrase, Source{
		DatabaseCopy: s.snapshot(), SecretKey: s.key, Storage: s.st, OrrbyVersion: "1.4.0",
		Now: func() time.Time { return time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC) },
	}, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	return out.Bytes(), m, e
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func fileSum(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // G304: a test file
	if err != nil {
		t.Fatal(err)
	}
	return sum(b)
}

// localTarget restores into a new data folder whose storage is local.
func localTarget(t *testing.T, schema int64) (Target, string) {
	t.Helper()
	dir := t.TempDir()
	return Target{DataDir: dir, KnownSchema: schema,
		Storage: func(context.Context, string, []byte) (storage.Storage, error) {
			return storage.NewLocal(filepath.Join(dir, "files"))
		}}, dir
}

// memStorage is a storage in memory, for the cases a local folder cannot
// show: a failing storage, a count of writes.
type memStorage struct {
	mu      sync.Mutex
	objects map[string][]byte
	puts    []string
	putErr  error
	statErr error
}

func newMem() *memStorage { return &memStorage{objects: map[string][]byte{}} }

func (m *memStorage) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	if m.putErr != nil {
		return 0, m.putErr
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = b
	m.puts = append(m.puts, key)
	return int64(len(b)), nil
}

func (m *memStorage) Open(_ context.Context, key string) (storage.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objects[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return memObject{bytes.NewReader(b)}, nil
}

func (m *memStorage) Stat(_ context.Context, key string) (storage.Info, error) {
	if m.statErr != nil {
		return storage.Info{}, m.statErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objects[key]
	if !ok {
		return storage.Info{}, storage.ErrNotFound
	}
	return storage.Info{Size: int64(len(b))}, nil
}

func (m *memStorage) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	return nil
}

func (m *memStorage) keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for k := range m.objects {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type memObject struct{ *bytes.Reader }

func (memObject) Close() error            { return nil }
func (o memObject) Info() storage.Info    { return storage.Info{Size: o.Size()} }

// noStaging fails when dir holds a staging folder.
func noStaging(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, StagingDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a staging folder is left: %v", err)
	}
}
