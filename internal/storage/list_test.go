package storage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func listKeys(t *testing.T, l Lister) ([]string, error) {
	t.Helper()
	var keys []string
	err := l.List(t.Context(), func(o Listed) error {
		keys = append(keys, o.Key)
		return nil
	})
	slices.Sort(keys)
	return keys, err
}

// TestLocalListOnlyKeys: the walk lists the objects and thumbnails Orrby
// stored, with their dates, and nothing else of the folder: not a file
// named otherwise, not a key in the wrong folder, not a link, not tmp.
func TestLocalListOnlyKeys(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	l, err := NewLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	const a, b = "aa000000-0000-4000-8000-000000000001", "bb000000-0000-4000-8000-000000000002"
	for _, k := range []string{a, ThumbPrefix + b} {
		if _, err := l.Put(t.Context(), k, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(root, "objects", "aa", a), old, old); err != nil {
		t.Fatal(err)
	}
	foreign := map[string]string{
		"objects/aa/notes.txt":                            "x",
		"objects/cc/aa000000-0000-4000-8000-000000000003": "x", // wrong folder
		"objects/aa/AA000000-0000-4000-8000-000000000004": "x", // upper case
		"tmp/cc000000-0000-4000-8000-000000000005":        "x",
		"secret.key": "x",
		"objects/ccc/cc000000-0000-4000-8000-000000000006":   "x",
		"thumbs/dd/dd000000-0000-4000-8000-000000000007.png": "x",
	}
	for p, body := range foreign {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A link named like a key, pointing outside: never listed (so never deleted).
	link := filepath.Join(root, "objects", "ee", "ee000000-0000-4000-8000-000000000008")
	if err := os.MkdirAll(filepath.Dir(link), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "secret.key"), link); err != nil {
		t.Fatal(err)
	}
	var dates []time.Time
	err = l.List(t.Context(), func(o Listed) error {
		if o.Key == a {
			dates = append(dates, o.Info.ModTime)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := listKeys(t, l)
	if want := []string{a, ThumbPrefix + b}; !slices.Equal(keys, want) {
		t.Fatalf("List = %v, want %v", keys, want)
	}
	if len(dates) != 1 || !dates[0].Equal(old) {
		t.Fatalf("date of %s = %v, want %v", a, dates, old)
	}
}

// TestLocalListErrors: a missing objects folder or an error of fn ends the
// listing with an error, never a silent partial list.
func TestLocalListErrors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	l, err := NewLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Put(t.Context(), "aa000000-0000-4000-8000-000000000001", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	if err := l.List(t.Context(), func(Listed) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("List with a failing fn = %v, want stop", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := l.List(ctx, func(Listed) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("List with a cancelled context = %v, want context.Canceled", err)
	}
	if err := os.RemoveAll(filepath.Join(root, "objects")); err != nil {
		t.Fatal(err)
	}
	if _, err := listKeys(t, l); err == nil {
		t.Fatal("List without the objects folder succeeded")
	}
}

// listFake answers ListObjectsV2 with pages of two names each; page "fail"
// answers an error, and "truncated" says more follows without a token.
type listFake struct {
	pages [][]string
	fail  int // index of the page that fails (-1: none)
	cut   int // index of the page truncated without a token (-1: none)
}

func (f *listFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("list-type") != "2" {
		http.Error(w, "unexpected", http.StatusBadRequest)
		return
	}
	page := 0
	if tok := q.Get("continuation-token"); tok != "" {
		_, _ = fmt.Sscanf(tok, "p%d", &page)
	}
	if page == f.fail {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>fake</Message><RequestId>FAKE</RequestId></Error>`)
		return
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>orrby-bucket</Name>`)
	for _, name := range f.pages[page] {
		fmt.Fprintf(&b, `<Contents><Key>%s</Key><LastModified>2026-11-01T10:00:00.000Z</LastModified><ETag>"e"</ETag><Size>3</Size><StorageClass>STANDARD</StorageClass></Contents>`, name)
	}
	switch {
	case page == f.cut:
		b.WriteString(`<IsTruncated>true</IsTruncated>`)
	case page+1 < len(f.pages):
		fmt.Fprintf(&b, `<IsTruncated>true</IsTruncated><NextContinuationToken>p%d</NextContinuationToken>`, page+1)
	default:
		b.WriteString(`<IsTruncated>false</IsTruncated>`)
	}
	b.WriteString(`</ListBucketResult>`)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = fmt.Fprint(w, b.String())
}

// TestS3List: pages are followed; names outside the prefix or not keys are
// skipped; an error on a later page, or a page truncated without a token,
// is an error (an incomplete list), never a short list; no prefix refuses.
func TestS3List(t *testing.T) {
	t.Parallel()
	const k1, k2, k3 = "aa000000-0000-4000-8000-000000000001", "bb000000-0000-4000-8000-000000000002",
		"cc000000-0000-4000-8000-000000000003"
	pages := [][]string{
		{"o/" + k1, "o/notes.txt"},
		{"o/thumbs/" + k2, "o/.orrby-test/" + k3},
		{"o/" + k3, "o/backups/orrby.db"},
	}
	cases := []struct {
		name      string
		fail, cut int
		want      []string
		wantErr   bool
	}{
		{"complete", -1, -1, []string{k1, k3, ThumbPrefix + k2}, false},
		{"error on page 2", 1, -1, nil, true},
		{"truncated without a token", -1, 1, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ts := httptest.NewServer(&listFake{pages: pages, fail: tc.fail, cut: tc.cut})
			defer ts.Close()
			cfg := fakeConfig(ts.URL)
			cfg.Prefix = "o/"
			s, err := NewS3(cfg)
			if err != nil {
				t.Fatal(err)
			}
			keys, err := listKeys(t, s)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("List = %v, nil; want an error", keys)
				}
				return
			}
			if err != nil || !slices.Equal(keys, tc.want) {
				t.Fatalf("List = %v, %v; want %v", keys, err, tc.want)
			}
		})
	}
	s, err := NewS3(fakeConfig("http://127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := listKeys(t, s); !errors.Is(err, ErrNotListable) {
		t.Fatalf("List without a prefix = %v, want ErrNotListable", err)
	}
}
