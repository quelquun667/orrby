package api

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/storage"
)

// pacedBucket is a bucket that sends an object in steps: each step waits for
// a token on release, writes its bytes, then says so on sent. It is a slow
// bucket whose pace the test holds.
type pacedBucket struct {
	*fakeBucket
	step    int
	release chan struct{}
	sent    chan struct{}
}

func (p *pacedBucket) OpenAt(ctx context.Context, name string, offset int64, etag string) (io.ReadCloser, error) {
	body, err := p.fakeBucket.OpenAt(ctx, name, offset, etag)
	if err != nil {
		return nil, err
	}
	return &pacedReader{ReadCloser: body, ctx: ctx, p: p}, nil
}

type pacedReader struct {
	io.ReadCloser
	ctx  context.Context
	p    *pacedBucket
	left int
}

func (r *pacedReader) Read(b []byte) (int, error) {
	if r.left == 0 {
		select {
		case <-r.p.release:
		case <-r.ctx.Done():
			return 0, r.ctx.Err()
		}
		r.left = r.p.step
	}
	n, err := r.ReadCloser.Read(b[:min(len(b), r.left)])
	r.left -= n
	if r.left == 0 {
		r.p.sent <- struct{}{}
	}
	return n, err
}

// A slow download: successive GET /setup/restore, with bytes arriving
// between them, give a received that grows. The page draws its bar from it.
func TestRestoreS3ProgressGrowsWhileTheBucketIsSlow(t *testing.T) {
	re, f := s3Env(t)
	data := "0123456789abcdef"
	f.put(goodBackup, data, "etag-1")
	pb := &pacedBucket{fakeBucket: f, step: 4, release: make(chan struct{}, 8), sent: make(chan struct{}, 8)}
	re.srv.restore.openBucket = func(storage.S3Config) (restoreBucket, error) { return pb, nil }

	wantStatus(t, re.download(goodBackup), http.StatusAccepted)
	st := re.s3Status()
	if st.Download == nil || st.Download.State != downloadRunning || st.Upload == nil || st.Upload.Size != int64(len(data)) {
		t.Fatalf("the first status = %+v %+v", st.Download, st.Upload)
	}
	if st.Upload.Received != 0 {
		t.Errorf("received before any byte = %d", st.Upload.Received)
	}
	last := st.Upload.Received
	for i := 1; i <= 3; i++ {
		pb.release <- struct{}{}
		<-pb.sent
		st = re.waitS3("the bytes of a step", func(s restoreS3StatusJSON) bool {
			return s.Upload != nil && s.Upload.Received > last
		})
		if want := int64(4 * i); st.Upload.Received != want {
			t.Errorf("step %d: received = %d; want %d", i, st.Upload.Received, want)
		}
		if st.Download == nil || st.Download.State != downloadRunning {
			t.Errorf("step %d: download = %+v; want running", i, st.Download)
		}
		last = st.Upload.Received
	}
	pb.release <- struct{}{}
	<-pb.sent
	if end := re.waitS3("the end", finished); end.Upload.Received != int64(len(data)) {
		t.Errorf("end: received = %d", end.Upload.Received)
	}
}
