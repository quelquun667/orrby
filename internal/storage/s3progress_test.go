package storage

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// slowS3 is a fake S3 that takes in a PUT slowly but steadily, like a slow
// line: a small chunk at a time.
type slowS3 struct {
	mu         sync.Mutex
	start, end time.Time
	got        int64
}

func (f *slowS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Amz-Request-Id", "FAKE")
	if r.Method != http.MethodPut {
		w.WriteHeader(http.StatusNotImplemented)
		return
	}
	f.mu.Lock()
	f.start = time.Now()
	f.mu.Unlock()
	buf := make([]byte, 64<<10)
	var n int64
	for {
		time.Sleep(4 * time.Millisecond)
		k, err := r.Body.Read(buf)
		n += int64(k)
		if err != nil {
			break
		}
	}
	f.mu.Lock()
	f.end, f.got = time.Now(), n
	f.mu.Unlock()
	w.Header().Set("ETag", `"d41d8cd98f00b204e9800998ecf8427e"`)
	w.WriteHeader(http.StatusOK)
}

// sentRecorder is a body that records when S3 reports its bytes sent.
type sentRecorder struct {
	*bytes.Reader
	mu    sync.Mutex
	times []time.Time
	bytes int64
}

func (s *sentRecorder) Sent(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.times = append(s.times, time.Now())
	s.bytes += int64(n)
}

var _ SendReporter = (*sentRecorder)(nil)

// TestS3PutReportsEveryByteSent: on a slow S3 that keeps taking the body,
// Put reports the bytes as they are sent, all along the transfer, not once
// when the body is read: a caller that cancels a transfer making no
// progress keeps a slow one going.
func TestS3PutReportsEveryByteSent(t *testing.T) {
	t.Parallel()
	fake := &slowS3{}
	ts := httptest.NewServer(fake)
	t.Cleanup(ts.Close)
	s, err := NewS3(fakeConfig(ts.URL))
	if err != nil {
		t.Fatal(err)
	}
	const size = 15 << 20 // one PUT, read by the fake in about a second
	body := &sentRecorder{Reader: bytes.NewReader(make([]byte, size))}
	n, err := s.Put(t.Context(), "11111111-1111-4111-8111-111111111111", body)
	if err != nil {
		t.Fatal(err)
	}
	if n != size || fake.got < size {
		t.Fatalf("stored %d, the fake read %d, want %d", n, fake.got, size)
	}
	body.mu.Lock()
	defer body.mu.Unlock()
	if body.bytes < size {
		t.Fatalf("%d bytes reported sent, want at least %d", body.bytes, size)
	}
	took := fake.end.Sub(fake.start)
	last := body.times[len(body.times)-1]
	// The kernel's buffers take the last few MiB at once; before that, the
	// reports follow the fake's pace.
	if spread := last.Sub(body.times[0]); spread < took/3 {
		t.Fatalf("bytes reported over %v of a %v transfer: not as they were sent", spread, took)
	}
}
