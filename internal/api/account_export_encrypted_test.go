package api

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/agecrypt"
)

// The default work factor takes a second and 256 MiB per export, many
// times more under the race detector. Set before any test runs.
func init() { agecrypt.SetWorkFactorForTests(10) }

const exportPass = "a long walk by the sea" //nolint:gosec // a test passphrase, not a credential

// postExport sends POST /account/export as the page's form does.
func postExport(f *filesTest, passphrase string, opts ...reqOpt) *httptest.ResponseRecorder {
	form := url.Values{"passphrase": {passphrase}}.Encode()
	opts = append([]reqOpt{withHeader("Content-Type", "application/x-www-form-urlencoded")}, opts...)
	return f.do(http.MethodPost, "/api/v1/account/export", form, opts...)
}

// unzipBytes reads a zip's entries.
func unzipBytes(t *testing.T, b []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	got := map[string]string{}
	for _, e := range zr.File {
		rc, err := e.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		got[e.Name] = string(body)
	}
	return got
}

// The encrypted archive opens with the passphrase (agecrypt, as `age -d`)
// to the same archive as GET's, but for the README that says how to open
// it; its name ends with .zip.age; the audit says only that it was
// encrypted; the passphrase is in no line of the log nor of the audit.
func TestAccountExportEncrypted(t *testing.T) {
	var logs bytes.Buffer
	addons := newExportAddons(t, http.StatusOK)
	f := newFilesTest(t, func(o *Options) {
		o.Addons = addons
		o.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	f.addFile("top", f.alexSpace, "", "top.txt", "top")

	plain := f.do(http.MethodGet, "/api/v1/account/export", nil, withCookie(f.alexC))
	wantStatus(t, plain, http.StatusOK)
	rec := postExport(f, exportPass, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	h := rec.Header()
	if cd := h.Get("Content-Disposition"); !strings.HasPrefix(cd, `attachment`) ||
		!strings.Contains(cd, `"orrby-alex-`+f.clock.UTC().Format("2006-01-02")+`.zip.age"`) {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if h.Get("Content-Type") != "application/octet-stream" || h.Get("Cache-Control") != "no-store" {
		t.Errorf("headers = %v", h)
	}
	if !agecrypt.IsAge(rec.Body.Bytes()) {
		t.Fatalf("not an age file: %q", rec.Body.Bytes()[:min(40, rec.Body.Len())])
	}
	if _, err := agecrypt.Decrypt(bytes.NewReader(rec.Body.Bytes()), exportPass+"x"); !errors.Is(err, agecrypt.ErrWrongPassphrase) {
		t.Errorf("another passphrase: %v", err)
	}
	r, err := agecrypt.Decrypt(bytes.NewReader(rec.Body.Bytes()), exportPass)
	if err != nil {
		t.Fatal(err)
	}
	zipped, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	got, want := unzipBytes(t, zipped), unzipBytes(t, plain.Body.Bytes())
	if zipNames(got) != zipNames(want) {
		t.Errorf("entries = %s\nwant %s", zipNames(got), zipNames(want))
	}
	for name, body := range want {
		if name != "README.txt" && got[name] != body {
			t.Errorf("%s = %q, want %q", name, got[name], body)
		}
	}
	readme := got["README.txt"]
	name := "orrby-alex-" + f.clock.UTC().Format("2006-01-02") + ".zip"
	if !strings.HasPrefix(readme, want["README.txt"]) || !strings.Contains(readme, "age -d -o "+name+" "+name+".age") {
		t.Errorf("README.txt = %q", readme)
	}
	if strings.Contains(want["README.txt"], "age -d") {
		t.Error("the plain archive's README speaks of age")
	}

	if n := f.count(`SELECT count(*) FROM audit_log WHERE action = 'account.export' AND json_extract(details, '$.encrypted') = 1`); n != 1 {
		t.Errorf("audit rows of an encrypted export = %d, want 1", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_log WHERE action = 'account.export' AND json_extract(details, '$.encrypted') IS NULL`); n != 1 {
		t.Errorf("audit rows of a plain export = %d, want 1", n)
	}
	if n := f.count(`SELECT count(*) FROM audit_log WHERE details LIKE ?`, "%sea%"); n != 0 {
		t.Errorf("the passphrase is in %d audit rows", n)
	}

	// JSON, for API clients.
	rec = f.do(http.MethodPost, "/api/v1/account/export", map[string]any{"passphrase": exportPass}, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	if !agecrypt.IsAge(rec.Body.Bytes()) {
		t.Error("JSON body: not an age file")
	}

	if logs.Len() == 0 {
		t.Fatal("nothing was logged: the capture does not work")
	}
	if strings.Contains(logs.String(), "sea") {
		t.Errorf("the passphrase is in the log:\n%s", logs.String())
	}
}

// Under 12 characters (not bytes), and in the address, refused before
// anything is made; the switch off, refused as GET.
func TestAccountExportEncryptedRefused(t *testing.T) {
	addons := newExportAddons(t, http.StatusOK)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	for _, p := range []string{"", "eleven char", strings.Repeat("é", 11)} {
		d := wantError(t, postExport(f, p, withCookie(f.alexC)), http.StatusBadRequest, "passphrase_too_short")
		if !strings.Contains(d.Message, "12") {
			t.Errorf("message = %q", d.Message)
		}
	}
	wantError(t, f.do(http.MethodPost, "/api/v1/account/export", map[string]any{"passphrase": "short"}, withCookie(f.alexC)),
		http.StatusBadRequest, "passphrase_too_short")
	wantStatus(t, postExport(f, strings.Repeat("é", 12), withCookie(f.alexC)), http.StatusOK)
	wantStatus(t, postExport(f, "twelve chars", withCookie(f.alexC)), http.StatusOK)

	rec := f.do(http.MethodPost, "/api/v1/account/export?passphrase=a+long+walk+by+the+sea", "", withCookie(f.alexC))
	wantError(t, rec, http.StatusBadRequest, "bad_request")
	if len(addons.callers) != 6 { // per export: notes, the calendars listing, the one calendar
		t.Errorf("addon calls = %v: only the 2 exports made (3 calls each) should call them", addons.callers)
	}

	rec = f.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"personalExport": false}, withCookie(f.adminC))
	wantStatus(t, rec, http.StatusOK)
	wantError(t, postExport(f, exportPass, withCookie(f.alexC)), http.StatusForbidden, "export_disabled")
	wantError(t, postExport(f, "short", withCookie(f.alexC)), http.StatusForbidden, "export_disabled")
}

// A form posted from another site is refused (checkOrigin): with its own
// Origin, or with none and no Referer; nothing is made.
func TestAccountExportEncryptedCrossSite(t *testing.T) {
	addons := newExportAddons(t, http.StatusOK)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	for _, opts := range [][]reqOpt{
		{withHeader("Origin", "https://evil.example")},
		{withHeader("Origin", "null")},
		{withHeader("Origin", ""), withHeader("Referer", "")},
		{withHeader("Origin", ""), withHeader("Referer", "https://evil.example/page")},
	} {
		rec := postExport(f, exportPass, append(opts, withCookie(f.alexC))...)
		wantError(t, rec, http.StatusForbidden, "forbidden")
	}
	if len(addons.callers) != 0 {
		t.Errorf("the addons were called: %v", addons.callers)
	}
	if n := f.count(`SELECT count(*) FROM audit_log WHERE action = 'account.export'`); n != 0 {
		t.Errorf("audit rows = %d", n)
	}
}

func TestExportPassphraseOK(t *testing.T) {
	for _, c := range []struct {
		p  string
		ok bool
	}{
		{"", false},
		{"eleven char", false},
		{"twelve chars", true},
		{strings.Repeat("é", 11), false},
		{strings.Repeat("é", 12), true},
		{strings.Repeat("\U0001D11E", 12), true},
	} {
		if got := exportPassphraseOK(c.p); got != c.ok {
			t.Errorf("exportPassphraseOK(%q) = %v", c.p, got)
		}
	}
	if minExportPassphrase != 12 {
		t.Errorf("minExportPassphrase = %d", minExportPassphrase)
	}
}
