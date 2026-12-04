package api

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/agecrypt"
)

// A passphrase in the address is refused, never answered with a plain
// zip (GET) nor taken with a real body beside it (POST); nothing is made.
func TestAccountExportPassphraseInAddress(t *testing.T) {
	addons := newExportAddons(t, http.StatusOK)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	f.addFile("top", f.alexSpace, "", "top.txt", "top")
	q := "?passphrase=" + url.QueryEscape(exportPass)
	rec := f.do(http.MethodGet, "/api/v1/account/export"+q, nil, withCookie(f.alexC))
	wantError(t, rec, http.StatusBadRequest, "bad_request")
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("GET Content-Type = %q", ct)
	}
	form := url.Values{"passphrase": {exportPass}}.Encode()
	rec = f.do(http.MethodPost, "/api/v1/account/export"+q, form, withCookie(f.alexC),
		withHeader("Content-Type", "application/x-www-form-urlencoded"))
	wantError(t, rec, http.StatusBadRequest, "bad_request")
	rec = f.do(http.MethodPost, "/api/v1/account/export"+q, map[string]any{"passphrase": exportPass}, withCookie(f.alexC))
	wantError(t, rec, http.StatusBadRequest, "bad_request")
	if len(addons.callers) != 0 {
		t.Errorf("addon calls = %v", addons.callers)
	}
	wantStatus(t, f.do(http.MethodGet, "/api/v1/account/export?other=1", nil, withCookie(f.alexC)), http.StatusOK)
}

// Characters are counted after trimming and NFC; only spaces or invisible
// characters are too short; control characters and invalid UTF-8 are not
// text.
func TestExportPassphraseError(t *testing.T) {
	for _, c := range []struct {
		name, p string
		want    error
	}{
		{"eleven", "eleven char", errPassphraseTooShort},
		{"twelve", "twelve chars", nil},
		{"12 spaces", strings.Repeat(" ", 12), errPassphraseTooShort},
		{"12 no-break spaces", strings.Repeat("\u00a0", 12), errPassphraseTooShort},
		{"12 zero-width spaces", strings.Repeat("\u200b", 12), errPassphraseTooShort},
		{"word joiners and spaces", strings.Repeat("\u2060 \u3000", 6), errPassphraseTooShort},
		{"padded with spaces", "   eleven char   ", errPassphraseTooShort},
		{"6 letters with a separate accent", strings.Repeat("e\u0301", 6), errPassphraseTooShort},
		{"12 letters with a separate accent", strings.Repeat("e\u0301", 12), nil},
		{"NUL inside", "abcdefghijk\x00l", errPassphraseInvalid},
		{"tab inside", "abcdefghijk\tl", errPassphraseInvalid},
		{"invalid UTF-8", strings.Repeat("\xff", 12), errPassphraseInvalid},
		{"spaces inside", "a b c d e f g h", nil},
	} {
		if got := exportPassphraseError(c.p); got != c.want { //nolint:errorlint // the very value
			t.Errorf("%s: exportPassphraseError(%q) = %v, want %v", c.name, c.p, got, c.want)
		}
	}
}

// The route answers each refused passphrase with its code before anything
// is made, as a form and as JSON alike; a passphrase with spaces around
// is kept as sent, so the archive opens with exactly what was typed.
func TestAccountExportPassphraseRefused(t *testing.T) {
	addons := newExportAddons(t, http.StatusOK)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	f.addFile("top", f.alexSpace, "", "top.txt", "top")
	for _, c := range []struct{ p, json, code string }{
		{"eleven char", `"eleven char"`, "passphrase_too_short"},
		{strings.Repeat("\u200b", 12), `"` + strings.Repeat(`\u200b`, 12) + `"`, "passphrase_too_short"},
		{strings.Repeat("e\u0301", 6), `"` + strings.Repeat("e\u0301", 6) + `"`, "passphrase_too_short"},
		{"abcdefghijk\x00l", `"abcdefghijk\u0000l"`, "passphrase_invalid"},
		{strings.Repeat("\xff", 12), `"` + strings.Repeat("\xff", 12) + `"`, "passphrase_invalid"},
		{"abcdefghijklmn\xffopqrstuvwxy", "\"abcdefghijklmn\xffopqrstuvwxy\"", "passphrase_invalid"},
	} {
		wantError(t, postExport(f, c.p, withCookie(f.alexC)), http.StatusBadRequest, c.code)
		wantError(t, f.do(http.MethodPost, "/api/v1/account/export", `{"passphrase":`+c.json+`}`, withCookie(f.alexC)),
			http.StatusBadRequest, c.code)
	}
	if len(addons.callers) != 0 {
		t.Errorf("addon calls = %v", addons.callers)
	}
	spaced := "  " + exportPass + "  "
	rec := postExport(f, spaced, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	if _, err := agecrypt.Decrypt(bytes.NewReader(rec.Body.Bytes()), exportPass); !errors.Is(err, agecrypt.ErrWrongPassphrase) {
		t.Errorf("trimmed passphrase: %v, want the wrong passphrase", err)
	}
	if _, err := agecrypt.Decrypt(bytes.NewReader(rec.Body.Bytes()), spaced); err != nil {
		t.Errorf("passphrase as sent: %v", err)
	}
}

// The same passphrase gives the same key as a form and as JSON: what each
// way encrypts, the passphrase as typed opens, accents and all.
func TestAccountExportPassphraseFormAndJSON(t *testing.T) {
	f := newFilesTest(t)
	f.addFile("top", f.alexSpace, "", "top.txt", "top")
	p := "Crème brûlée à l'été é\u0301 \U0001F600"
	form := postExport(f, p, withCookie(f.alexC))
	wantStatus(t, form, http.StatusOK)
	js := f.do(http.MethodPost, "/api/v1/account/export", map[string]any{"passphrase": p}, withCookie(f.alexC))
	wantStatus(t, js, http.StatusOK)
	for name, rec := range map[string]*httptest.ResponseRecorder{"form": form, "JSON": js} {
		r, err := agecrypt.Decrypt(bytes.NewReader(rec.Body.Bytes()), p)
		if err == nil {
			_, err = io.ReadAll(r)
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Once read, the passphrase is gone from the request's form maps, which
// live as long as the export.
func TestReadExportPassphraseClearsForm(t *testing.T) {
	form := url.Values{"passphrase": {exportPass}, "other": {"x"}}.Encode()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/account/export?a=b", strings.NewReader(form))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	p, ok := readExportPassphrase(httptest.NewRecorder(), r)
	if !ok || p != exportPass {
		t.Fatalf("read %q, %v", p, ok)
	}
	if r.PostForm != nil || r.Form != nil {
		t.Errorf("form maps kept: PostForm %v, Form %v", r.PostForm, r.Form)
	}
}
