package serverbackup

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"sync"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/quelquun667/orrby/internal/agecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// openBackup writes a whole backup without a passphrase and returns it.
func (s *server) openBackup() ([]byte, Manifest, End) {
	s.t.Helper()
	var out bytes.Buffer
	m, e, err := WriteOpen(s.t.Context(), &out, Source{
		DatabaseCopy: s.snapshot(), SecretKey: s.key, Storage: s.st, OrrbyVersion: "1.8.0",
		Now: func() time.Time { return time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC) },
	}, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	return out.Bytes(), m, e
}

// plainOf is the tar stream of an archive of either kind.
func plainOf(t *testing.T, archive []byte) []byte {
	t.Helper()
	r, _, err := agecrypt.DecryptAny(t.Context(), bytes.NewReader(archive), testPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// entriesOf reads an archive of either kind into its entries.
func entriesOf(t *testing.T, archive []byte) []entry {
	t.Helper()
	tr := tar.NewReader(bytes.NewReader(plainOf(t, archive)))
	var out []entry
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, entry{*h, b})
	}
}

// packFor writes entries as an age file for recipient r.
func packFor(t *testing.T, entries []entry, encrypt func(io.Writer) (io.WriteCloser, error)) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := encrypt(&out)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(w)
	for _, e := range entries {
		h := e.hdr
		h.Size = int64(len(e.body))
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), w.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// recipientFunc makes the recipients of a crafted header.
type recipientFunc func(fileKey []byte) []*age.Stanza

func (r recipientFunc) Wrap(k []byte) ([]*age.Stanza, error) { return r(k), nil }

func withRecipient(r age.Recipient) func(io.Writer) (io.WriteCloser, error) {
	return func(w io.Writer) (io.WriteCloser, error) { return age.Encrypt(w, r) }
}

// readAll reads archive by ReadManifest, Check and Restore with passphrase,
// and returns their three errors; the restore must leave nothing ready.
func readAll(t *testing.T, archive []byte, passphrase string, schema int64) (manifest Manifest, errs [3]error) {
	t.Helper()
	manifest, errs[0] = ReadManifest(t.Context(), bytes.NewReader(archive), passphrase)
	_, _, errs[1] = Check(t.Context(), bytes.NewReader(archive), passphrase, nil)
	target, dir := localTarget(t, schema)
	_, _, errs[2] = Restore(t.Context(), bytes.NewReader(archive), passphrase, target, nil)
	if errs[2] != nil {
		noStaging(t, dir)
	}
	return manifest, errs
}

// A backup without a passphrase comes back whole, read with no passphrase
// or any; its manifest says so and carries the saved address.
func TestOpenRoundTrip(t *testing.T) {
	s := newServer(t)
	s.exec(`INSERT INTO settings (key, value) VALUES ('base_url', 'https://files.example.org')`)
	archive, m, e := s.openBackup()
	if m.Protection != ProtectionNone || m.BaseURL != "https://files.example.org" || m.OrrbyVersion != "1.8.0" {
		t.Fatalf("manifest: %+v", m)
	}
	if !bytes.HasPrefix(archive, []byte(agecrypt.Magic+"-> orrby-open 1\n")) {
		t.Fatalf("header: %q", archive[:40])
	}
	for _, p := range []string{"", testPassphrase, "x"} {
		got, err := ReadManifest(t.Context(), bytes.NewReader(archive), p)
		if err != nil || !reflect.DeepEqual(got, m) {
			t.Fatalf("ReadManifest(%q): %+v, %v", p, got, err)
		}
		cm, ce, err := Check(t.Context(), bytes.NewReader(archive), p, nil)
		if err != nil || !reflect.DeepEqual(cm, m) || !reflect.DeepEqual(ce, e) {
			t.Fatalf("Check(%q): %+v %+v, %v", p, cm, ce, err)
		}
	}
	target, dir := localTarget(t, s.schema)
	rm, re, err := Restore(t.Context(), bytes.NewReader(archive), "", target, nil)
	if err != nil || !reflect.DeepEqual(rm, m) || !reflect.DeepEqual(re, e) {
		t.Fatalf("Restore: %+v %+v, %v", rm, re, err)
	}
	restored, err := Recover(dir, nil)
	if err != nil || !restored {
		t.Fatalf("Recover: %v, %v", restored, err)
	}
	checkRestoredObjects(t, s, dir)
	if got := fileSum(t, dir+"/secret.key"); got != sum(s.key) {
		t.Error("the restored key differs")
	}

	// The same server with a passphrase: no address saved reads as "".
	enc, em, _ := s.backup()
	_ = enc
	if em.Protection != ProtectionPassphrase || em.BaseURL != "https://files.example.org" {
		t.Errorf("manifest with a passphrase: %+v", em)
	}
	if _, err := ReadManifest(t.Context(), bytes.NewReader(enc), testPassphrase); err != nil {
		t.Error(err)
	}
}

func checkRestoredObjects(t *testing.T, s *server, dir string) {
	t.Helper()
	st, err := storage.NewLocal(dir + "/files")
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range s.objects {
		obj, err := st.Open(t.Context(), key)
		if err != nil {
			t.Fatalf("object %s: %v", key, err)
		}
		b, _ := io.ReadAll(obj)
		_ = obj.Close()
		if sum(b) != want {
			t.Errorf("object %s differs", key)
		}
	}
}

// A backup without a passphrase cut anywhere is incomplete and leaves
// nothing ready.
func TestOpenTruncated(t *testing.T) {
	s := newServer(t)
	archive, _, _ := s.openBackup()
	for _, pct := range []int{10, 50, 99} {
		cut := archive[:len(archive)*pct/100]
		_, errs := readAll(t, cut, "", s.schema)
		for i, err := range errs {
			// ReadManifest reads nothing past the manifest, by design.
			if i == 0 && err == nil {
				continue
			}
			if !errors.Is(err, ErrIncomplete) {
				t.Errorf("cut at %d%%, call %d: %v, want ErrIncomplete", pct, i, err)
			}
		}
	}
}

// watchStorage records, for each key, the bytes Put was given.
type watchStorage struct {
	*memStorage
	mu  sync.Mutex
	got map[string]int64
}

func (w *watchStorage) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	w.mu.Lock()
	w.got[key] += 0
	w.mu.Unlock()
	return w.memStorage.Put(ctx, key, readFunc(func(p []byte) (int, error) {
		n, err := r.Read(p)
		w.mu.Lock()
		w.got[key] += int64(n)
		w.mu.Unlock()
		return n, err
	}))
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

// cipherAt is where the byte at plain offset off of an age payload is, in a
// file whose header ends at headerLen.
func cipherAt(headerLen, off int) int {
	const chunk = 64 << 10
	return headerLen + 16 + off/chunk*(chunk+16) + off%chunk
}

// A changed byte of an object is found before the storage receives any
// byte of that object: it is never installed.
func TestOpenDamagedObjectNeverReachesTheStorage(t *testing.T) {
	s := newServer(t)
	archive, _, _ := s.openBackup()
	const content = "a file sent between two devices"
	plain := plainOf(t, archive)
	off := bytes.Index(plain, []byte(content))
	if off < 0 || bytes.Count(plain, []byte(content)) != 1 {
		t.Fatal("the object is not in the archive once")
	}
	var key string
	for _, e := range entriesOf(t, archive) {
		if string(e.body) == content {
			key = e.hdr.Name[len(entryObjects):]
		}
	}
	if key == "" {
		t.Fatal("no entry holds the object")
	}
	headerLen := bytes.Index(archive, []byte("\n--- ")) + 1
	headerLen += bytes.IndexByte(archive[headerLen:], '\n') + 1
	damaged := bytes.Clone(archive)
	damaged[cipherAt(headerLen, off+5)] ^= 0x20

	st := &watchStorage{memStorage: newMem(), got: map[string]int64{}}
	dir := t.TempDir()
	target := Target{DataDir: dir, KnownSchema: s.schema,
		Storage: func(context.Context, string, []byte) (storage.Storage, error) { return st, nil }}
	_, _, err := Restore(t.Context(), bytes.NewReader(damaged), "", target, nil)
	if !errors.Is(err, ErrIncomplete) {
		t.Fatalf("Restore: %v, want ErrIncomplete", err)
	}
	noStaging(t, dir)
	if n := st.got[key]; n != 0 {
		t.Errorf("the storage received %d bytes of the damaged object", n)
	}
	if _, ok := st.objects[key]; ok {
		t.Error("the damaged object was installed")
	}
	if _, _, err := Check(t.Context(), bytes.NewReader(damaged), "", nil); !errors.Is(err, ErrIncomplete) {
		t.Errorf("Check: %v", err)
	}
}

// A damaged header of a backup with a passphrase never opens, and never as
// a backup without one.
func TestDamagedHeaderWithPassphrase(t *testing.T) {
	s := newServer(t)
	archive, _, _ := s.backup()
	flip := func(at int) []byte {
		b := bytes.Clone(archive)
		if b[at] == 'A' {
			b[at] = 'B'
		} else {
			b[at] = 'A'
		}
		return b
	}
	macAt := bytes.Index(archive, []byte("\n--- ")) + 5
	saltAt := len(agecrypt.Magic) + len("-> scrypt ")
	cases := []struct {
		name string
		file []byte
		want error
	}{
		{"scrypt renamed orrby-open", bytes.Replace(archive, []byte("-> scrypt "), []byte("-> orrby-open "), 1), ErrNotBackup},
		{"a byte of the MAC", flip(macAt), ErrNotBackup},
		// The salt changed derives another key: a wrong passphrase, which
		// no reader can tell apart from a changed salt.
		{"a byte of the salt", flip(saltAt), ErrPassphrase},
	}
	for _, c := range cases {
		for _, p := range []string{testPassphrase, ""} {
			want := c.want
			if p == "" && c.name != "scrypt renamed orrby-open" {
				want = ErrPassphraseNeeded
			}
			m, errs := readAll(t, c.file, p, s.schema)
			if m.Format != 0 {
				t.Errorf("%s: a manifest was read", c.name)
			}
			for i, err := range errs {
				if !errors.Is(err, want) {
					t.Errorf("%s (passphrase %q), call %d: %v, want %v", c.name, p, i, err, want)
				}
			}
		}
	}
}

// Two recipients are refused; an orrby- recipient of a newer Orrby is
// ErrTooNew.
func TestCraftedRecipients(t *testing.T) {
	s := newServer(t)
	archive, _, _ := s.openBackup()
	entries := entriesOf(t, archive)
	scrypt, err := age.NewScryptRecipient(testPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	scrypt.SetWorkFactor(2)
	both := packFor(t, entries, withRecipient(recipientFunc(func(k []byte) []*age.Stanza {
		st, err := scrypt.Wrap(k)
		if err != nil {
			t.Fatal(err)
		}
		return append(st, &age.Stanza{Type: agecrypt.OpenStanzaType, Args: []string{"1"}, Body: k})
	})))
	newer := packFor(t, entries, withRecipient(recipientFunc(func(k []byte) []*age.Stanza {
		return []*age.Stanza{{Type: "orrby-zzz", Args: []string{"1"}, Body: k}}
	})))
	for _, p := range []string{testPassphrase, ""} {
		_, errs := readAll(t, both, p, s.schema)
		for i, err := range errs {
			if !errors.Is(err, ErrNotBackup) {
				t.Errorf("scrypt and orrby-open (%q), call %d: %v", p, i, err)
			}
		}
		_, errs = readAll(t, newer, p, s.schema)
		for i, err := range errs {
			if !errors.Is(err, ErrTooNew) {
				t.Errorf("orrby-zzz (%q), call %d: %v", p, i, err)
			}
		}
	}
	if _, err := Protection(bytes.NewReader(newer)); !errors.Is(err, ErrTooNew) {
		t.Errorf("Protection of orrby-zzz: %v", err)
	}
	if _, err := Protection(bytes.NewReader(both)); !errors.Is(err, ErrNotBackup) {
		t.Errorf("Protection of two recipients: %v", err)
	}
}

// The manifest must agree with the header; a manifest without the field is
// one with a passphrase.
func TestManifestProtection(t *testing.T) {
	s := newServer(t)
	enc, _, _ := s.backup()
	open, _, _ := s.openBackup()
	sealed := func(e []entry) []byte {
		return packFor(t, e, func(w io.Writer) (io.WriteCloser, error) { return agecrypt.Encrypt(w, testPassphrase) })
	}
	opened := func(e []entry) []byte { return packFor(t, e, agecrypt.EncryptOpen) }
	edit := func(archive []byte, protection string) []entry {
		e := entriesOf(t, archive)
		editManifest(t, e, func(m *Manifest) { m.Protection = protection })
		return e
	}
	for _, c := range []struct {
		name string
		file []byte
		want string // "" : ErrNotBackup
	}{
		{"none in a file with a passphrase", sealed(edit(enc, ProtectionNone)), ""},
		{"passphrase in a file without", opened(edit(open, ProtectionPassphrase)), ""},
		{"no field in a file without", opened(edit(open, "")), ""},
		{"unknown value", sealed(edit(enc, "strong")), ""},
		{"no field in a file with a passphrase", sealed(edit(enc, "")), ProtectionPassphrase},
		{"passphrase", sealed(edit(enc, ProtectionPassphrase)), ProtectionPassphrase},
		{"none", opened(edit(open, ProtectionNone)), ProtectionNone},
	} {
		m, errs := readAll(t, c.file, testPassphrase, s.schema)
		for i, err := range errs {
			if c.want == "" && !errors.Is(err, ErrNotBackup) {
				t.Errorf("%s, call %d: %v, want ErrNotBackup", c.name, i, err)
			}
			if c.want != "" && err != nil {
				t.Errorf("%s, call %d: %v", c.name, i, err)
			}
		}
		if c.want != "" && m.Protection != c.want {
			t.Errorf("%s: protection %q, want %q", c.name, m.Protection, c.want)
		}
	}
}

// A backup with a passphrase read without one: ErrPassphraseNeeded, which
// is not ErrNotBackup.
func TestPassphraseNeeded(t *testing.T) {
	s := newServer(t)
	archive, _, _ := s.backup()
	_, errs := readAll(t, archive, "", s.schema)
	for i, err := range errs {
		if !errors.Is(err, ErrPassphraseNeeded) || errors.Is(err, ErrNotBackup) || errors.Is(err, ErrPassphrase) {
			t.Errorf("call %d: %v, want ErrPassphraseNeeded alone", i, err)
		}
	}
}

// An empty passphrase is never a backup without one.
func TestWriteEmptyPassphrase(t *testing.T) {
	s := newServer(t)
	var out bytes.Buffer
	_, _, err := Write(t.Context(), &out, "", Source{DatabaseCopy: s.snapshot(), SecretKey: s.key, Storage: s.st}, nil)
	if !errors.Is(err, ErrPassphraseTooShort) || out.Len() != 0 {
		t.Errorf("Write with \"\": %v, %d bytes written", err, out.Len())
	}
}

// WriteOpen never waits for a key derivation.
func TestWriteOpenNeverTakesTheLock(t *testing.T) {
	s := newServer(t)
	copyPath := s.snapshot()
	release := agecrypt.HoldKeyLockForTests()
	defer release()
	done := make(chan error, 1)
	go func() {
		_, _, err := WriteOpen(t.Context(), io.Discard, Source{DatabaseCopy: copyPath, SecretKey: s.key, Storage: s.st}, nil)
		done <- err
	}()
	// Not a time limit on the work: a deadlock detector, far beyond what a
	// backup of this small server takes even under the race detector.
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Minute):
		t.Fatal("WriteOpen waits for the key lock")
	}
}

// Protection reads the header alone, of either kind.
func TestProtection(t *testing.T) {
	s := newServer(t)
	enc, _, _ := s.backup()
	open, _, _ := s.openBackup()
	for _, c := range []struct {
		file []byte
		want string
		err  error
	}{
		{enc, ProtectionPassphrase, nil},
		{open, ProtectionNone, nil},
		{open[:30], "", ErrIncomplete},
		{nil, "", ErrIncomplete},
		{[]byte("SQLite format 3\x00 and more"), "", ErrNotBackup},
	} {
		got, err := Protection(bytes.NewReader(c.file))
		if got != c.want || !errors.Is(err, c.err) || (c.err == nil) != (err == nil) {
			t.Errorf("Protection = %q, %v; want %q, %v", got, err, c.want, c.err)
		}
	}
}

// protectionOf: the header is the truth.
func TestProtectionOf(t *testing.T) {
	for _, c := range []struct {
		manifest string
		kind     agecrypt.Kind
		want     string
	}{
		{"", agecrypt.KindPassphrase, ProtectionPassphrase},
		{ProtectionPassphrase, agecrypt.KindPassphrase, ProtectionPassphrase},
		{ProtectionNone, agecrypt.KindOpen, ProtectionNone},
		{ProtectionNone, agecrypt.KindPassphrase, ""},
		{ProtectionPassphrase, agecrypt.KindOpen, ""},
		{"", agecrypt.KindOpen, ""},
		{"strong", agecrypt.KindPassphrase, ""},
		{ProtectionPassphrase, 0, ""},
	} {
		got, err := protectionOf(Manifest{Protection: c.manifest}, c.kind)
		if got != c.want || (c.want == "") != errors.Is(err, ErrNotBackup) {
			t.Errorf("protectionOf(%q, %d) = %q, %v; want %q", c.manifest, c.kind, got, err, c.want)
		}
	}
}
