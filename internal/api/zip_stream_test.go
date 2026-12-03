package api

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// spyStorage wraps the blobs of a test: it counts the objects opened and
// closed, and can give a blob other content (endless, or failing).
type spyStorage struct {
	storage.Storage
	mu     sync.Mutex
	open   int
	closed chan struct{}
	// content, when it holds the key, replaces what is read from the blob.
	content map[string]func() io.Reader
	// onOpen, when not nil, runs at each Open.
	onOpen func(key string)
}

func newSpyStorage(s storage.Storage) *spyStorage {
	return &spyStorage{Storage: s, closed: make(chan struct{}, 100), content: map[string]func() io.Reader{}}
}

func (s *spyStorage) Open(ctx context.Context, key string) (storage.Object, error) {
	if s.onOpen != nil {
		s.onOpen(key)
	}
	obj, err := s.Storage.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.open++
	s.mu.Unlock()
	o := &spyObject{Object: obj, s: s, r: obj}
	if c, ok := s.content[key]; ok {
		o.r = c()
	}
	return o, nil
}

// opened is how many objects were opened, and stillOpen how many of them
// are not closed.
func (s *spyStorage) counts() (opened, stillOpen int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open, s.open - len(s.closed)
}

type spyObject struct {
	storage.Object
	s    *spyStorage
	r    io.Reader
	once sync.Once
}

func (o *spyObject) Read(p []byte) (int, error) { return o.r.Read(p) }

func (o *spyObject) Close() error {
	o.once.Do(func() { o.s.closed <- struct{}{} })
	return o.Object.Close()
}

// endless is an endless stream of zeros.
type endless struct{}

func (endless) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// failAfter gives n zeros, then an error.
func failAfter(n int64) io.Reader {
	return io.MultiReader(io.LimitReader(endless{}, n), readerFunc(func([]byte) (int, error) {
		return 0, errors.New("disk error")
	}))
}

// openFDs counts the open descriptors of the test process (Linux).
func openFDs(t *testing.T) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skip("no /proc/self/fd")
	}
	return len(ents)
}

// settled waits up to 2 seconds for cond, polling: goroutines and
// descriptors take a moment to go once a connection is closed.
func settled(cond func() bool) bool {
	for range 200 {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}

// zipServer serves the real router over TCP, with a spy on the blobs.
func zipServer(t *testing.T) (*filesTest, *spyStorage, *httptest.Server, *http.Client) {
	t.Helper()
	f := newFilesTest(t)
	spy := newSpyStorage(f.srv.storage)
	f.srv.storage = spy
	ts := httptest.NewServer(f.h)
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(func() {
		client.CloseIdleConnections()
		ts.Close()
	})
	return f, spy, ts, client
}

func zipGet(t *testing.T, ctx context.Context, f *filesTest, ts *httptest.Server, client *http.Client, ids ...string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/zip/"+f.zipToken(f.alexC, ids...), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(f.alexC)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	return resp
}

// A read that fails in the middle of a file cuts the connection: the
// client gets an error, not an end, and what it has is no zip; the file
// read is closed.
func TestZipStreamReadError(t *testing.T) {
	f, spy, ts, client := zipServer(t)
	f.addFile("a", f.alexSpace, "", "a.txt", "alpha")
	key := f.addFile("b", f.alexSpace, "", "b.jpg", "x")
	f.exec(`UPDATE nodes SET size = ? WHERE id = 'b'`, 4<<20)
	spy.content[key] = func() io.Reader { return failAfter(1 << 20) }

	resp := zipGet(t, t.Context(), f, ts, client, "a", "b")
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err == nil {
		t.Errorf("the zip ended cleanly after %d bytes: the connection was not cut", len(body))
	}
	if _, err := zip.NewReader(bytes.NewReader(body), int64(len(body))); err == nil {
		t.Error("a cut zip reads as a whole one")
	}
	if !settled(func() bool { opened, open := spy.counts(); return opened == 2 && open == 0 }) {
		opened, open := spy.counts()
		t.Errorf("%d opened, %d not closed", opened, open)
	}
	if !settled(func() bool { return len(f.srv.zipSlots) == 0 }) {
		t.Errorf("%d zip slots left taken", len(f.srv.zipSlots))
	}
}

// A connection closed by the client stops the zip: the file read is closed
// within 100 ms, and no goroutine or descriptor is left behind.
func TestZipStreamClientGone(t *testing.T) {
	f, spy, ts, client := zipServer(t)
	key := f.addFile("big", f.alexSpace, "", "big.jpg", "x")
	f.exec(`UPDATE nodes SET size = ? WHERE id = 'big'`, 1<<30)
	spy.content[key] = func() io.Reader { return endless{} }
	goroutines, fds := runtime.NumGoroutine(), openFDs(t)

	ctx, cancel := context.WithCancel(t.Context())
	resp := zipGet(t, ctx, f, ts, client, "big")
	if _, err := io.ReadFull(resp.Body, make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	// The slot is held while the zip is sent, not only until it begins.
	if n := len(f.srv.zipSlots); n != 1 {
		t.Errorf("%d zip slots held while sending; want 1", n)
	}
	cut := time.Now()
	cancel()
	_ = resp.Body.Close()
	select {
	case <-spy.closed:
		if d := time.Since(cut); d > 100*time.Millisecond {
			t.Errorf("the file was closed %v after the connection", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the file read was never closed")
	}
	client.CloseIdleConnections()
	if !settled(func() bool { return runtime.NumGoroutine() <= goroutines && openFDs(t) <= fds }) {
		t.Errorf("goroutines %d -> %d, descriptors %d -> %d", goroutines, runtime.NumGoroutine(), fds, openFDs(t))
	}
}

// A client that stops reading is cut once a zip makes no progress for
// zipIdle: its writes fail, the file read is closed.
func TestZipStreamIdle(t *testing.T) {
	old := zipIdle
	zipIdle = 200 * time.Millisecond
	t.Cleanup(func() { zipIdle = old })
	f, spy, ts, client := zipServer(t)
	key := f.addFile("big", f.alexSpace, "", "big.jpg", "x")
	f.exec(`UPDATE nodes SET size = 0 WHERE id = 'big'`)
	spy.content[key] = func() io.Reader { return endless{} }

	resp := zipGet(t, t.Context(), f, ts, client, "big")
	defer func() { _ = resp.Body.Close() }()
	// Nothing read: the socket's buffers fill, then the writes wait.
	select {
	case <-spy.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("a zip nobody reads was not cut")
	}
}
