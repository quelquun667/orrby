package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// newCryptEnv is newEnv with a vault, the managed storage given as an S3
// one (kind s3: backend is the bucket, or a local folder standing for it
// when the routes never reach the engine), the factory whose Crypt the
// bucket shares, and the administrator's session.
func newCryptEnv(t *testing.T, kind string, backend func(f *storage.Factory) storage.Storage) (*testEnv, *http.Cookie) {
	t.Helper()
	keyPath := filepath.Join(t.TempDir(), "secret.key")
	factory := storage.NewFactory(storage.NewCrypt())
	e := newEnv(t, func(o *Options) {
		v, err := secrets.Open(t.Context(), o.DB, slog.New(slog.DiscardHandler), keyPath)
		if err != nil {
			t.Fatal(err)
		}
		b := o.Storage
		if backend != nil {
			b = backend(factory)
		}
		o.Secrets, o.DataDir, o.StorageFactory = v, t.TempDir(), factory
		o.Storage = storage.NewHolder(b, storage.Status{Kind: kind, State: storage.StateReady})
	})
	return e, e.setupAdmin()
}

// minioCryptBackend is a new bucket of the test MinIO, built by the
// factory (so it shares its Crypt); the test is skipped without MinIO.
func minioCryptBackend(t *testing.T) func(f *storage.Factory) storage.Storage {
	t.Helper()
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: fmt.Sprint("orrby-crypt-", time.Now().UnixNano()), Prefix: "orrby/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY")),
	}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}
	return func(f *storage.Factory) storage.Storage {
		s3, err := f.S3(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s3
	}
}

func (e *testEnv) cryptRow() store.FilesCrypt {
	e.t.Helper()
	row, err := e.srv.q.GetFilesCrypt(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	return row
}

func (e *testEnv) cryptKey(admin *http.Cookie) RecoveryKeyFile {
	e.t.Helper()
	rec := e.do(http.MethodPost, "/api/v1/admin/storage/encryption/key", nil, withCookie(admin))
	wantStatus(e.t, rec, http.StatusOK)
	var f RecoveryKeyFile
	if err := json.Unmarshal(rec.Body.Bytes(), &f); err != nil {
		e.t.Fatal(err)
	}
	return f
}

func cryptStart(id string, stored, accept bool) map[string]any {
	return map[string]any{"keyId": id, "keyStored": stored, "acceptPlainCopies": accept}
}

func decodeEncryption(t *testing.T, rec interface{ Bytes() []byte }) filesEncryptionJSON {
	t.Helper()
	var out struct {
		Encryption filesEncryptionJSON `json:"encryption"`
	}
	if err := json.Unmarshal(rec.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Encryption
}

// TestConfirmFilesCrypt: the routes that give out the key, start a pass
// either way or approve problems ask the password again (R9).
func TestConfirmFilesCrypt(t *testing.T) {
	e, admin := newCryptEnv(t, storage.KindS3, nil)
	e.staleBy()
	for _, c := range []struct {
		route string
		body  any
	}{
		{"/api/v1/admin/storage/encryption/key", nil},
		{"/api/v1/admin/storage/encryption/start", cryptStart("0011223344556677", true, true)},
		{"/api/v1/admin/storage/encryption/disable", map[string]any{"confirm": true}},
		{"/api/v1/admin/storage/encryption/approve", map[string]any{"problems": 0}},
	} {
		wantConfirmRequired(t, e.do(http.MethodPost, c.route, c.body, withCookie(admin)), confirmByPassword, false)
	}
	if row := e.cryptRow(); row.KeyID != "" {
		t.Errorf("a refused request made a key: %+v", row)
	}
	// The routes that change nothing do not ask it.
	rec := e.do(http.MethodPost, "/api/v1/admin/storage/encryption/pause", nil, withCookie(admin))
	wantError(t, rec, http.StatusConflict, "not_running")
}

// TestFilesCryptKeySame: the key route makes the key once, then gives the
// same one at each call; the vault holds it, the row names it, the journal
// says each export with its id only.
func TestFilesCryptKeySame(t *testing.T) {
	e, admin := newCryptEnv(t, storage.KindS3, nil)
	first := e.cryptKey(admin)
	second := e.cryptKey(admin)
	if first.Text != second.Text || first.KeyID != second.KeyID || first.KeyID == "" {
		t.Fatalf("two calls gave two keys: %s, %s", first.KeyID, second.KeyID)
	}
	key, err := filecrypt.DecodeRecovery(first.Text)
	if err != nil || filecrypt.KeyID(key) != first.KeyID {
		t.Fatalf("the file does not hold the key of its id (%v)", err)
	}
	row := e.cryptRow()
	if row.KeyID != first.KeyID || !row.RecoveryShownAt.Valid || row.State != "off" {
		t.Errorf("row %+v", row)
	}
	if _, err := e.srv.secrets.Get(t.Context(), "files.key."+first.KeyID); err != nil {
		t.Errorf("the vault has no files.key.%s: %v", first.KeyID, err)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'storage.files_key_exported'
		AND details LIKE '%"keyId":"` + first.KeyID + `"%' AND details LIKE '%"by":"admin"%'`); n != 2 {
		t.Errorf("%d export lines, want 2", n)
	}
	words := strings.Fields(strings.ReplaceAll(first.Text, "-", " "))
	if n := e.count(`SELECT count(*) FROM audit_log WHERE details LIKE ?`, "%"+words[len(words)-3]+"%"); n != 0 {
		t.Error("the journal holds the recovery key")
	}
	// A key made for the setup is first given out as the setup's.
	e.exec(`UPDATE files_crypt SET recovery_shown_at = NULL`)
	_ = e.cryptKey(admin)
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'storage.files_key_exported' AND details LIKE '%"by":"setup"%'`); n != 1 {
		t.Errorf("%d setup export lines, want 1", n)
	}
	// On the local disk: refused.
	l, la := newCryptEnv(t, storage.KindLocal, nil)
	wantError(t, l.do(http.MethodPost, "/api/v1/admin/storage/encryption/key", nil, withCookie(la)), http.StatusConflict, "local_storage")
}

// TestFilesCryptStartRefusals: the start refuses without a key, without the
// recovery key given out or stored away, with another key's id, during a
// move, and on the local disk; nothing changes.
func TestFilesCryptStartRefusals(t *testing.T) {
	e, admin := newCryptEnv(t, storage.KindS3, nil)
	post := func(body any, status int, code string) {
		t.Helper()
		wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/encryption/start", body, withCookie(admin)), status, code)
	}
	post(cryptStart("0011223344556677", true, true), http.StatusConflict, "files_key_none")
	post(cryptStart("", true, true), http.StatusUnprocessableEntity, "validation")
	f := e.cryptKey(admin)
	post(cryptStart("0011223344556677", true, true), http.StatusConflict, "files_key_changed")
	post(cryptStart(f.KeyID, false, true), http.StatusUnprocessableEntity, "recovery_not_stored")
	e.exec(`UPDATE files_crypt SET recovery_shown_at = NULL`)
	post(cryptStart(f.KeyID, true, true), http.StatusConflict, "recovery_not_downloaded")
	e.exec(`UPDATE files_crypt SET recovery_shown_at = 1`)
	e.openMove("copying", storage.KindLocal, "{}")
	post(cryptStart(f.KeyID, true, true), http.StatusConflict, "storage_move_running")
	if row := e.cryptRow(); row.State != "off" || e.srv.factory.Crypt().State() != filecrypt.StateOff {
		t.Errorf("a refused start changed the state: %s", row.State)
	}
	l, la := newCryptEnv(t, storage.KindLocal, nil)
	wantError(t, l.do(http.MethodPost, "/api/v1/admin/storage/encryption/start", cryptStart(f.KeyID, true, true), withCookie(la)),
		http.StatusConflict, "local_storage")
}

// TestFilesCryptTurnBack (MinIO): a pass paused on problems has a way out
// (Next 9a and 9b): disable from encrypting, encrypt again from decrypting.
// With nothing to handle, each ends at once.
func TestFilesCryptTurnBack(t *testing.T) {
	e, admin := newCryptEnv(t, storage.KindS3, minioCryptBackend(t))
	ctx := t.Context()
	f := e.cryptKey(admin)
	pausedIn := func(st filecrypt.State) {
		t.Helper()
		row := e.cryptRow()
		if _, err := e.srv.q.StartFilesCryptPass(ctx, store.StartFilesCryptPassParams{To: string(st), From: row.State, Now: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.srv.q.PauseFilesCrypt(ctx, string(filecrypt.PauseProblems)); err != nil {
			t.Fatal(err)
		}
		e.srv.factory.Crypt().SetState(st)
	}
	// Encrypting, paused on problems: a start is refused, a disable passes.
	pausedIn(filecrypt.StateEncrypting)
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/encryption/start", cryptStart(f.KeyID, true, true), withCookie(admin)),
		http.StatusConflict, "files_crypt_running")
	rec := e.do(http.MethodPost, "/api/v1/admin/storage/encryption/disable", map[string]any{"confirm": true}, withCookie(admin))
	wantStatus(t, rec, http.StatusAccepted)
	if got := decodeEncryption(t, rec.Body); got.State != "off" {
		t.Fatalf("after the way out: %+v", got)
	}
	// From on, a disable that finds nothing to handle ends at once too; then
	// decrypting, paused on problems: encrypt again.
	e.exec(`UPDATE files_crypt SET key_id = ?, recovery_shown_at = 1`, f.KeyID)
	pausedIn(filecrypt.StateEncrypting)
	e.exec(`UPDATE files_crypt SET paused = 0, pause_reason = ''`)
	if _, err := e.srv.q.FinishFilesCryptPass(ctx, store.FinishFilesCryptPassParams{To: "on", From: "encrypting", Now: 2, PassID: e.cryptRow().PassID}); err != nil {
		t.Fatal(err)
	}
	pausedIn(filecrypt.StateDecrypting)
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/storage/encryption/disable", map[string]any{"confirm": true}, withCookie(admin)),
		http.StatusConflict, "files_crypt_running")
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/encryption/start", cryptStart(f.KeyID, true, true), withCookie(admin))
	wantStatus(t, rec, http.StatusAccepted)
	if got := decodeEncryption(t, rec.Body); got.State != "on" || e.srv.factory.Crypt().State() != filecrypt.StateOn {
		t.Fatalf("after encrypting again: %+v", got)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'storage.files_encryption_started'
		AND details LIKE '%"versioning":"off"%' AND details LIKE '%"warnings":0%'`); n != 1 {
		t.Errorf("%d start lines with the versioning and the warnings, want 1", n)
	}
}

// TestRecoveryKeyFileNoKeyInFormat: printed, formatted or logged, the
// recovery key file shows its id and name, never its text (A-F-g).
func TestRecoveryKeyFileNoKeyInFormat(t *testing.T) {
	f := RecoveryKeyFile{KeyID: "9e4d0b08ef4dbef7", FileName: "orrby-files-key-2026-12-17.txt", Text: "ORRBY-FILES-KEY-1-SECRET-TEXT"}
	var b bytes.Buffer
	l := slog.New(slog.NewJSONHandler(&b, nil))
	l.Info("x", "file", f)
	l.Info("x", slog.Any("file", f))
	slog.New(slog.NewTextHandler(&b, nil)).Info("x", "file", f)
	fmt.Fprint(&b, f, fmt.Sprintf("%v %+v %#v %s %q", f, f, f, f, f), f.String(), f.GoString(), fmt.Errorf("e: %v", f))
	if strings.Contains(b.String(), "SECRET") {
		t.Fatalf("the text shows: %s", b.String())
	}
	if !strings.Contains(b.String(), f.KeyID) {
		t.Error("the id does not show")
	}
}
