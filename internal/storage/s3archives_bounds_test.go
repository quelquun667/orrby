package storage

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/netguard"
)

// endlessListing is a hostile service: every page of a listing says more
// follow. Half the names are archives, half are names List refuses. It
// gives up after maxPages (the test's own bound) and samples the heap.
type endlessListing struct {
	mu       sync.Mutex
	pages    int
	maxPages int
	peak     uint64
}

func (e *endlessListing) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	if r.Method != http.MethodGet || !r.URL.Query().Has("list-type") {
		http.Error(w, "unexpected", http.StatusBadRequest)
		return
	}
	e.mu.Lock()
	e.pages++
	page, last := e.pages, e.pages >= e.maxPages
	if page%5 == 0 {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		e.peak = max(e.peak, ms.HeapAlloc)
	}
	e.mu.Unlock()
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>orrby-bucket</Name><IsTruncated>%v</IsTruncated><NextContinuationToken>t%d</NextContinuationToken><KeyCount>1000</KeyCount>`, !last, page)
	for i := range 1000 {
		name := fmt.Sprintf("orrby-backups/orrby-backup-%07d-%04d.orrby", page, i)
		if i%2 == 1 {
			name = fmt.Sprintf("orrby-backups/junk-%07d-%04d.txt", page, i)
		}
		fmt.Fprintf(&b, `<Contents><Key>%s</Key><Size>7</Size><ETag>&quot;%s&quot;</ETag><LastModified>2026-12-01T03:00:00.000Z</LastModified></Contents>`, name, fakeETag)
	}
	b.WriteString(`</ListBucketResult>`)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, b.String())
}

// TestS3ArchivesListBounded: a service that pages without end is read up to
// maxListEntries entries, refused names counted too, then List stops with
// ErrListTooLong; the heap stays bounded while it reads.
func TestS3ArchivesListBounded(t *testing.T) {
	e := &endlessListing{maxPages: 200} // 200 000 entries if nothing stops
	ts := httptest.NewServer(e)
	t.Cleanup(ts.Close)
	cfg := fakeConfig(ts.URL)
	cfg.Prefix = "orrby-backups/"
	a, err := NewS3Archives(cfg)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	objs, _, err := a.List(t.Context(), 0)
	if !errors.Is(err, ErrListTooLong) || objs != nil {
		t.Fatalf("List of an endless listing = %d objects, %v; want ErrListTooLong", len(objs), err)
	}
	if S3Reason(err) != S3ReasonOther {
		t.Errorf("reason = %q, want other", S3Reason(err))
	}
	e.mu.Lock()
	pages, peak := e.pages, e.peak
	e.mu.Unlock()
	// minio-go may ask for a page ahead of what List reads.
	if want := maxListEntries/1000 + 2; pages > want {
		t.Errorf("%d pages read, want %d at most", pages, want)
	}
	if grown := max(peak, before.HeapAlloc) - before.HeapAlloc; grown > 64<<20 {
		t.Errorf("the heap grew by %d MiB while listing", grown>>20)
	}
	t.Logf("%d pages in %s, heap peak +%d KiB", pages, time.Since(start), (max(peak, before.HeapAlloc)-before.HeapAlloc)>>10)
}

// TestS3EndpointASCIIOnly: a host beyond ASCII is refused (its punycode
// form is taken): lowercased, the Kelvin sign would be "k".
func TestS3EndpointASCIIOnly(t *testing.T) {
	t.Parallel()
	for endpoint, want := range map[string]string{
		"https://Kelvin.example.com":         fieldInvalid,
		"https://kélvin.example.com":         fieldInvalid,
		"https://%E2%84%AAelvin.example.com": fieldInvalid,
		"https://s3.K.example.com:9000/":     fieldInvalid,
		"https://xn--klvin-bsa.example.com":  "",
		"https://Kelvin.example.com:9000":    "",
		"http://192.168.1.20:9000":           "",
	} {
		cfg := fakeConfig(endpoint)
		if got := cfg.Validate()["endpoint"]; got != want {
			t.Errorf("Validate(%q) endpoint = %q, want %q", endpoint, got, want)
		}
	}
}

// TestS3ErrorKeepsTheNetguardRefusal: an address netguard refuses is seen
// by errors.Is through the S3Error; an error whose text only reads like
// netguard's (a hostile service's message) is not.
func TestS3ErrorKeepsTheNetguardRefusal(t *testing.T) {
	t.Parallel()
	a, err := NewS3Archives(fakeConfig("http://169.254.169.254"))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = a.List(t.Context(), 0)
	var se *S3Error
	if !errors.As(err, &se) || !errors.Is(err, netguard.ErrBlocked) || !errors.Is(err, ErrUnavailable) {
		t.Errorf("List of a blocked address = %v, want an S3Error that is netguard.ErrBlocked", err)
	}
	err = wrapS3(t.Context(), "get", errors.New("AccessDenied: "+netguard.ErrBlocked.Error()+": 10.0.0.1"))
	if !errors.As(err, &se) || errors.Is(err, netguard.ErrBlocked) || !errors.Is(err, ErrUnavailable) {
		t.Errorf("a service's own text = %v, want an S3Error that is not netguard.ErrBlocked", err)
	}
}
