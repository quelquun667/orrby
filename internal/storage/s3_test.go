package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/secrets"
)

// These tests run without an S3 service: a fake one answers what a real
// service answers in each failure. s3_minio_test.go runs against MinIO.

const (
	fakeAccess = "AKIAFAKEACCESS"
	fakeSecret = "fake-secret-that-must-never-show"
)

type fakeAnswer struct {
	status int
	code   string
}

// fakeS3 answers like S3: an unsigned request gets AccessDenied, a signed
// one the answer set for its kind (zero: success).
type fakeS3 struct {
	date              time.Time // the Date header; zero: the real time
	noDate, notS3     bool
	list, put, get, d fakeAnswer
	getBody           string
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	switch {
	case f.noDate:
		w.Header()["Date"] = nil // the server adds one otherwise
	case !f.date.IsZero():
		w.Header().Set("Date", f.date.UTC().Format(http.TimeFormat))
	}
	if f.notS3 {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html><body>A router's admin page</body></html>")
		return
	}
	w.Header().Set("X-Amz-Request-Id", "FAKE")
	var a fakeAnswer
	switch {
	case r.Header.Get("Authorization") == "":
		a = fakeAnswer{http.StatusForbidden, "AccessDenied"}
	case r.Method == http.MethodGet && r.URL.Query().Has("list-type"):
		if a = f.list; a.status == 0 {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>b</Name><KeyCount>0</KeyCount><MaxKeys>1</MaxKeys><IsTruncated>false</IsTruncated></ListBucketResult>`)
			return
		}
	case r.Method == http.MethodPut, r.Method == http.MethodPost:
		if a = f.put; a.status == 0 {
			w.Header().Set("ETag", `"0123456789abcdef0123456789abcdef"`)
			return
		}
	case r.Method == http.MethodGet, r.Method == http.MethodHead:
		if a = f.get; a.status == 0 {
			w.Header().Set("ETag", `"0123456789abcdef0123456789abcdef"`)
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			w.Header().Set("Content-Length", fmt.Sprint(len(f.getBody)))
			_, _ = io.WriteString(w, f.getBody)
			return
		}
	case r.Method == http.MethodDelete:
		if a = f.d; a.status == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(a.status)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>fake</Message><RequestId>FAKE</RequestId></Error>`, a.code)
}

func fakeConfig(endpoint string) S3Config {
	return S3Config{
		Endpoint: endpoint, Bucket: "orrby-bucket", PathStyle: true,
		AccessKey: secrets.NewValue(fakeAccess), SecretKey: secrets.NewValue(fakeSecret),
	}
}

// stepsOf renders a report as "step:outcome:reason ..." for comparisons.
func stepsOf(rep S3TestReport) string {
	parts := make([]string, 0, len(rep.Steps))
	for _, s := range rep.Steps {
		parts = append(parts, string(s.Step)+":"+string(s.Outcome)+":"+s.Reason)
	}
	return strings.Join(parts, " ")
}

func TestS3ReportsWhichStepFails(t *testing.T) {
	t.Parallel()
	skipped := func(steps ...string) string {
		out := make([]string, len(steps))
		for i, s := range steps {
			out[i] = s + ":skipped:"
		}
		return strings.Join(out, " ")
	}
	cases := []struct {
		name string
		fake fakeS3
		want string
	}{
		{"not an S3 service", fakeS3{notS3: true},
			"reach:failed:not_s3 " + skipped("clock", "credentials", "bucket", "write", "read", "delete")},
		// No Date header: the clock is unknown, the other steps still run;
		// bytes read back that differ are a mismatch, and the test object
		// is deleted anyway.
		{"no date, bytes differ", fakeS3{noDate: true, getBody: "not what was written"},
			"reach:ok: clock:failed:no_date credentials:ok: bucket:ok: write:ok: read:failed:mismatch delete:ok:"},
		{"revoked access key", fakeS3{list: fakeAnswer{403, "InvalidAccessKeyId"}},
			"reach:ok: clock:ok: credentials:failed:access_key " + skipped("bucket", "write", "read", "delete")},
		{"wrong secret key", fakeS3{list: fakeAnswer{403, "SignatureDoesNotMatch"}},
			"reach:ok: clock:ok: credentials:failed:signature " + skipped("bucket", "write", "read", "delete")},
		{"bucket deleted", fakeS3{list: fakeAnswer{404, "NoSuchBucket"}},
			"reach:ok: clock:ok: credentials:ok: bucket:failed:no_bucket " + skipped("write", "read", "delete")},
		{"bucket in another region", fakeS3{list: fakeAnswer{400, "AuthorizationHeaderMalformed"}},
			"reach:ok: clock:ok: credentials:ok: bucket:failed:wrong_region " + skipped("write", "read", "delete")},
		{"read-only keys", fakeS3{put: fakeAnswer{403, "AccessDenied"}},
			"reach:ok: clock:ok: credentials:ok: bucket:ok: write:failed:denied " + skipped("read", "delete")},
		// Keys that may not list the bucket may still use its objects.
		{"listing denied, objects allowed", fakeS3{list: fakeAnswer{403, "AccessDenied"}, put: fakeAnswer{403, "AccessDenied"}},
			"reach:ok: clock:ok: credentials:ok: bucket:ok: write:failed:denied " + skipped("read", "delete")},
		{"delete denied", fakeS3{getBody: "", d: fakeAnswer{403, "AccessDenied"}},
			"reach:ok: clock:ok: credentials:ok: bucket:ok: write:ok: read:failed:mismatch delete:failed:denied"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ts := httptest.NewServer(&tc.fake)
			defer ts.Close()
			rep := TestS3(t.Context(), fakeConfig(ts.URL))
			if got := stepsOf(rep); got != tc.want {
				t.Errorf("steps\n got %s\nwant %s", got, tc.want)
			}
			// Only a refused listing says so.
			if want := strings.HasPrefix(tc.name, "listing denied"); rep.ListDenied != want {
				t.Errorf("ListDenied = %v, want %v", rep.ListDenied, want)
			}
			for _, s := range rep.Steps {
				if strings.Contains(s.Detail, fakeSecret) || strings.Contains(s.Detail, fakeAccess) {
					t.Errorf("step %s detail %q holds a key", s.Step, s.Detail)
				}
			}
		})
	}
}

// TestS3ClockSkewed: a service 20 minutes ahead refuses the signatures; the
// clock step measures the gap before, so the checkup can say why.
func TestS3ClockSkewed(t *testing.T) {
	t.Parallel()
	fake := &fakeS3{date: time.Now().Add(20 * time.Minute), list: fakeAnswer{403, "RequestTimeTooSkewed"}}
	ts := httptest.NewServer(fake)
	defer ts.Close()
	rep := TestS3(t.Context(), fakeConfig(ts.URL))
	want := "reach:ok: clock:ok: credentials:failed:time_skewed bucket:skipped: write:skipped: read:skipped: delete:skipped:"
	if got := stepsOf(rep); got != want {
		t.Fatalf("steps\n got %s\nwant %s", got, want)
	}
	if d := rep.ClockSkew - 20*time.Minute; !rep.ClockKnown || d < -2*time.Second || d > 2*time.Second {
		t.Errorf("ClockSkew = %v (known %v), want 20m", rep.ClockSkew, rep.ClockKnown)
	}
}

// TestS3ClockSlowAnswer: the Date of a slow answer is read against the
// middle of the exchange, not its start (which would say "5 s ahead") nor
// its end.
func TestS3ClockSlowAnswer(t *testing.T) {
	t.Parallel()
	base := time.Now().UTC().Truncate(time.Second)
	fake := &fakeS3{date: base.Add(5 * time.Second)}
	ts := httptest.NewServer(fake)
	defer ts.Close()
	calls := 0
	now := func() time.Time { calls++; return base.Add(time.Duration(calls-1) * 10 * time.Second) }
	rep := testS3(t.Context(), fakeConfig(ts.URL), s3Probe{now: now})
	if !rep.ClockKnown || rep.ClockSkew < -time.Second || rep.ClockSkew > time.Second {
		t.Errorf("ClockSkew = %v (known %v), want about 0", rep.ClockSkew, rep.ClockKnown)
	}
}

func TestS3ReachFailures(t *testing.T) {
	t.Parallel()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + ln.Addr().String()
	_ = ln.Close()
	tlsSrv := httptest.NewTLSServer(&fakeS3{})
	defer tlsSrv.Close()
	for _, tc := range []struct{ endpoint, reason string }{
		{closed, S3ReasonRefused},
		{tlsSrv.URL, S3ReasonTLS}, // a self-signed certificate
		{"http://orrby-test.invalid", S3ReasonDNS},
	} {
		rep := TestS3(t.Context(), fakeConfig(tc.endpoint))
		want := "reach:failed:" + tc.reason + " clock:skipped: credentials:skipped: bucket:skipped: write:skipped: read:skipped: delete:skipped:"
		if got := stepsOf(rep); got != want {
			t.Errorf("%s: steps\n got %s\nwant %s", tc.endpoint, got, want)
		}
	}
}

// TestS3ErrorsAreUnavailable: a service that refuses or is down is
// ErrUnavailable with its reason (the API answers 503), a missing key is
// ErrNotFound, and a deleted object is a successful delete.
func TestS3ErrorsAreUnavailable(t *testing.T) {
	t.Parallel()
	fake := &fakeS3{put: fakeAnswer{403, "InvalidAccessKeyId"}, get: fakeAnswer{404, "NoSuchKey"}, d: fakeAnswer{404, "NoSuchKey"}}
	ts := httptest.NewServer(fake)
	defer ts.Close()
	s, err := NewS3(fakeConfig(ts.URL))
	if err != nil {
		t.Fatal(err)
	}
	key := "0f0e0d0c-0b0a-4908-8706-050403020100"
	_, err = s.Put(t.Context(), key, strings.NewReader("data"))
	var se *S3Error
	if !errors.Is(err, ErrUnavailable) || !errors.As(err, &se) || se.Reason != S3ReasonAccessKey {
		t.Errorf("Put error = %v, want ErrUnavailable with reason access_key", err)
	}
	if err != nil && (strings.Contains(err.Error(), fakeSecret) || strings.Contains(err.Error(), fakeAccess)) {
		t.Errorf("error %q holds a key", err)
	}
	if err := s.Delete(t.Context(), key); err != nil {
		t.Errorf("Delete of a missing key = %v, want nil", err)
	}
	if _, err := s.Put(t.Context(), "../escape", strings.NewReader("x")); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("Put(bad key) = %v, want ErrInvalidKey", err)
	}

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down, _ := NewS3(fakeConfig("http://" + ln.Addr().String()))
	_ = ln.Close()
	_, err = down.Stat(t.Context(), key)
	if !errors.As(err, &se) || !errors.Is(err, ErrUnavailable) || se.Reason != S3ReasonRefused {
		t.Errorf("Stat on a service that is down = %v, want ErrUnavailable refused", err)
	}
}

// TestStaleUpload: the start date of a multipart upload comes from the
// service's clock; a Put of this process is never stale, however old that
// date says it is.
func TestStaleUpload(t *testing.T) {
	t.Parallel()
	now := time.Now()
	for _, tc := range []struct {
		initiated time.Time
		sending   bool
		want      bool
	}{
		{now.Add(-48 * time.Hour), false, true},
		{now.Add(-time.Hour), false, false},
		{now.Add(-48 * time.Hour), true, false}, // the service's clock is days behind
		{now.Add(48 * time.Hour), false, false}, // or ahead
	} {
		if got := staleUpload(tc.initiated, now, 24*time.Hour, tc.sending); got != tc.want {
			t.Errorf("staleUpload(%v ago, sending %v) = %v, want %v", now.Sub(tc.initiated), tc.sending, got, tc.want)
		}
	}
}

func TestReaderSize(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p) //nolint:gosec // the test's own temporary file
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // test
	if r, n := readerSize(f); n != 10 || r != io.Reader(f) {
		t.Errorf("readerSize(file) = %d (same reader %v), want 10", n, r == io.Reader(f))
	}
	if _, err := f.Seek(4, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	r, n := readerSize(f)
	if _, isAt := r.(io.ReaderAt); n != 6 || isAt {
		t.Errorf("readerSize(file at 4) = %d (ReaderAt %v), want 6 without ReaderAt", n, isAt)
	}
	if _, n := readerSize(strings.NewReader("abc")); n != 3 {
		t.Errorf("readerSize(strings.Reader) = %d, want 3", n)
	}
	if _, n := readerSize(struct{ io.Reader }{strings.NewReader("abc")}); n != -1 {
		t.Errorf("readerSize(a stream) = %d, want -1", n)
	}
}

// TestS3ContextCancelled: a caller that gives up is not a service down.
func TestS3ContextCancelled(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(&fakeS3{})
	defer ts.Close()
	s, err := NewS3(fakeConfig(ts.URL))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = s.Stat(ctx, "0f0e0d0c-0b0a-4908-8706-050403020100")
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnavailable) {
		t.Errorf("Stat with a cancelled context = %v, want context.Canceled", err)
	}
}
