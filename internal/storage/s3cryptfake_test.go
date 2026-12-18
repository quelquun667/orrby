package storage

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// cryptFake is an S3 that keeps its objects in memory: ranged GETs pinned by
// an ETag, single and multipart PUTs (bodies in aws-chunked encoding
// included), server copies pinned by the source's ETag, listing. It
// records each request ("HEAD", "GET bytes=a-b", "PUT", "PART", ...).
type cryptFake struct {
	mu      sync.Mutex
	objs    map[string][]byte // by object name (prefix included)
	etags   map[string]string
	uploads map[string]map[int][]byte
	seq     int
	reqs    []string
	// noRange answers every GET with the whole object (200).
	noRange bool
	// holdFirstPart holds the first part until a second one arrives (or
	// for that long at most), to see two parts sent at once whatever the
	// time the sealing takes.
	holdFirstPart       time.Duration
	second              chan struct{} // closed when the second part arrives
	running, maxRunning int
	parts               int
	// onPut runs when a PUT's body is received; beforeCopy before a copy.
	onPut, beforeCopy func()
	// copyShort makes each server copy one byte short (a broken service).
	copyShort bool
}

func newCryptFake() *cryptFake {
	return &cryptFake{objs: map[string][]byte{}, etags: map[string]string{}, uploads: map[string]map[int][]byte{}}
}

// set stores an object as is (the fake's own write, not a request).
func (f *cryptFake) set(name string, b []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	f.objs[name] = bytes.Clone(b)
	f.etags[name] = fmt.Sprintf("etag-%d", f.seq)
}

func (f *cryptFake) get(name string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.objs[name]
	return bytes.Clone(b), ok
}

// requests returns the requests recorded since the last call.
func (f *cryptFake) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.reqs
	f.reqs = nil
	return r
}

// readBody reads a request body, decoding aws-chunked.
func readBody(r *http.Request) []byte {
	raw, _ := io.ReadAll(r.Body)
	if !strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING") {
		return raw
	}
	var out []byte
	br := bufio.NewReader(bytes.NewReader(raw))
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return out
		}
		hexSize, _, _ := strings.Cut(strings.TrimSpace(line), ";")
		n, err := strconv.ParseInt(hexSize, 16, 64)
		if err != nil || n == 0 {
			return out
		}
		chunk := make([]byte, n)
		if _, err := io.ReadFull(br, chunk); err != nil {
			return out
		}
		out = append(out, chunk...)
		_, _ = br.ReadString('\n')
	}
}

func (f *cryptFake) xml(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+body) //nolint:gosec // a fake service's answer to a test
}

func (f *cryptFake) fail(w http.ResponseWriter, code int, s3code string) {
	f.xml(w, code, `<Error><Code>`+s3code+`</Code><Message>fake</Message><RequestId>FAKE</RequestId></Error>`)
}

func (f *cryptFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/orrby-bucket"), "/")
	q := r.URL.Query()
	copySrc := r.Header.Get("X-Amz-Copy-Source")
	var body []byte
	if (r.Method == http.MethodPut || r.Method == http.MethodPost) && copySrc == "" {
		body = readBody(r)
		if f.onPut != nil && r.Method == http.MethodPut {
			f.onPut()
		}
	}
	if r.Method == http.MethodPut && q.Has("partNumber") {
		f.mu.Lock()
		f.running++
		f.parts++
		f.maxRunning = max(f.maxRunning, f.running)
		var wait chan struct{}
		if f.holdFirstPart > 0 {
			if f.second == nil {
				f.second = make(chan struct{})
			}
			switch f.parts {
			case 1:
				wait = f.second
			case 2:
				close(f.second)
			}
		}
		f.mu.Unlock()
		if wait != nil {
			select {
			case <-wait:
			case <-time.After(f.holdFirstPart):
			}
		}
		f.mu.Lock()
		f.running--
		f.mu.Unlock()
	}
	if copySrc != "" && f.beforeCopy != nil {
		f.beforeCopy()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	const date = "2026-12-11T10:00:00.000Z"
	record := r.Method
	if rg := r.Header.Get("Range"); rg != "" {
		record += " " + rg
	}
	switch {
	case q.Has("partNumber"):
		record = "PART"
	case copySrc != "":
		record = "COPY"
	}
	f.reqs = append(f.reqs, record)
	setMeta := func(name string) {
		w.Header().Set("ETag", `"`+f.etags[name]+`"`)
		w.Header().Set("Last-Modified", time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC).Format(http.TimeFormat))
	}
	switch {
	case name == "" && r.Method == http.MethodHead:
		w.WriteHeader(http.StatusOK)
	case name == "" && q.Has("uploads"):
		f.xml(w, 200, `<ListMultipartUploadsResult><Bucket>orrby-bucket</Bucket><IsTruncated>false</IsTruncated></ListMultipartUploadsResult>`)
	case name == "" && q.Has("list-type"):
		var sb strings.Builder
		names := make([]string, 0, len(f.objs))
		for n := range f.objs {
			if strings.HasPrefix(n, q.Get("prefix")) {
				names = append(names, n)
			}
		}
		slices.Sort(names)
		for _, n := range names {
			fmt.Fprintf(&sb, `<Contents><Key>%s</Key><LastModified>%s</LastModified><ETag>"%s"</ETag><Size>%d</Size><StorageClass>STANDARD</StorageClass></Contents>`,
				n, date, f.etags[n], len(f.objs[n]))
		}
		f.xml(w, 200, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>orrby-bucket</Name><Prefix>`+q.Get("prefix")+
			`</Prefix><KeyCount>`+strconv.Itoa(len(names))+`</KeyCount><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated>`+sb.String()+`</ListBucketResult>`)
	case r.Method == http.MethodHead:
		b, ok := f.objs[name]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		setMeta(name)
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodGet:
		b, ok := f.objs[name]
		if !ok {
			f.fail(w, 404, "NoSuchKey")
			return
		}
		if m := strings.Trim(r.Header.Get("If-Match"), `"`); m != "" && m != f.etags[name] {
			f.fail(w, 412, "PreconditionFailed")
			return
		}
		setMeta(name)
		rg := r.Header.Get("Range")
		if f.noRange || rg == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(b)
			return
		}
		var start, end int64
		if _, err := fmt.Sscanf(rg, "bytes=%d-%d", &start, &end); err != nil || start >= int64(len(b)) {
			f.fail(w, 416, "InvalidRange")
			return
		}
		end = min(end, int64(len(b))-1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(b)))
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(b[start : end+1])
	case r.Method == http.MethodPut && copySrc != "":
		src, _ := url.PathUnescape(strings.TrimPrefix(strings.TrimPrefix(copySrc, "/"), "orrby-bucket/"))
		b, ok := f.objs[src]
		if !ok {
			f.fail(w, 404, "NoSuchKey")
			return
		}
		if m := strings.Trim(r.Header.Get("X-Amz-Copy-Source-If-Match"), `"`); m != "" && m != f.etags[src] {
			f.fail(w, 412, "PreconditionFailed")
			return
		}
		if f.copyShort && len(b) > 0 {
			b = b[:len(b)-1]
		}
		f.seq++
		f.objs[name], f.etags[name] = bytes.Clone(b), fmt.Sprintf("etag-%d", f.seq)
		f.xml(w, 200, `<CopyObjectResult><LastModified>`+date+`</LastModified><ETag>"`+f.etags[name]+`"</ETag></CopyObjectResult>`)
	case r.Method == http.MethodPost && q.Has("uploads"):
		f.seq++
		id := fmt.Sprintf("up-%d", f.seq)
		f.uploads[id] = map[int][]byte{}
		f.xml(w, 200, `<InitiateMultipartUploadResult><Bucket>orrby-bucket</Bucket><Key>`+name+`</Key><UploadId>`+id+`</UploadId></InitiateMultipartUploadResult>`)
	case r.Method == http.MethodPut && q.Has("partNumber"):
		n, _ := strconv.Atoi(q.Get("partNumber"))
		f.uploads[q.Get("uploadId")][n] = body
		w.Header().Set("ETag", fmt.Sprintf(`"part-%d"`, n))
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPost && q.Has("uploadId"):
		parts := f.uploads[q.Get("uploadId")]
		var all []byte
		for i := 1; i <= len(parts); i++ {
			all = append(all, parts[i]...)
		}
		delete(f.uploads, q.Get("uploadId"))
		f.seq++
		f.objs[name], f.etags[name] = all, fmt.Sprintf("etag-%d", f.seq)
		f.xml(w, 200, `<CompleteMultipartUploadResult><Bucket>orrby-bucket</Bucket><Key>`+name+`</Key><ETag>"`+f.etags[name]+`"</ETag></CompleteMultipartUploadResult>`)
	case r.Method == http.MethodDelete && q.Has("uploadId"):
		delete(f.uploads, q.Get("uploadId"))
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut:
		f.seq++
		f.objs[name], f.etags[name] = body, fmt.Sprintf("etag-%d", f.seq)
		w.Header().Set("ETag", `"`+f.etags[name]+`"`)
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodDelete:
		delete(f.objs, name)
		delete(f.etags, name)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// cryptEnv is an S3 on a cryptFake, built by a factory whose Crypt has a
// key of its own (a test key, drawn at random).
type cryptEnv struct {
	fake  *cryptFake
	crypt *Crypt
	f     *Factory
	cfg   S3Config
	s     *S3
}

func newCryptEnv(t *testing.T, st filecrypt.State) *cryptEnv {
	t.Helper()
	fake := newCryptFake()
	ts := httptest.NewServer(fake)
	t.Cleanup(ts.Close)
	cfg := fakeConfig(ts.URL)
	cfg.Prefix = "files/"
	c := testCrypt(t, st)
	f := NewFactory(c)
	s, err := f.S3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &cryptEnv{fake: fake, crypt: c, f: f, cfg: cfg, s: s}
}

// testCrypt is a Crypt in state st with a key of its own (drawn at
// random: never a real key).
func testCrypt(t *testing.T, st filecrypt.State) *Crypt {
	t.Helper()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	ring, err := filecrypt.NewKeyring(map[string][]byte{filecrypt.KeyID(key): key})
	if err != nil {
		t.Fatal(err)
	}
	c := NewCrypt()
	c.SetRing(ring)
	c.SetState(st)
	return c
}

// raw is the object of key as stored.
func (e *cryptEnv) raw(t *testing.T, key string) []byte {
	t.Helper()
	b, ok := e.fake.get(e.cfg.Prefix + key)
	if !ok {
		t.Fatalf("no object %s", key)
	}
	return b
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func isSealed(b []byte) bool {
	return bytes.HasPrefix(b, []byte("age-encryption.org/v1\n-> orrby-files "))
}
