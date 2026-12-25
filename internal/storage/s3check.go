package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
)

// s3Probe is what TestS3 depends on, replaced in tests.
type s3Probe struct {
	now func() time.Time
	rt  http.RoundTripper // nil: the storage's transport
}

// s3TestObjectSize is the size of the test object: small, but more than one
// read buffer.
const s3TestObjectSize = 64 << 10

// testS3 runs the steps of TestS3. Each step runs only when the ones it
// needs passed; the clock only needs an answer, so its failure skips
// nothing.
func testS3(ctx context.Context, cfg S3Config, p s3Probe) S3TestReport {
	ctx, cancel := context.WithTimeout(ctx, S3TestTimeout)
	defer cancel()
	t := &s3Test{rep: S3TestReport{Steps: make([]S3StepResult, 0, 7)}}
	if p.rt == nil {
		u, _ := url.Parse(cfg.Endpoint)
		p.rt = s3Transport(u != nil && u.Scheme == "https")
	}

	date, reached := t.reach(ctx, cfg, p)
	t.clock(date, reached)
	// No retry: the test says what happens now, quickly.
	client, err := newS3Client(cfg, p.rt, 1)
	if err != nil || !reached {
		t.skipRest(S3StepCredentials, err)
		return t.rep
	}
	if !t.credentialsAndBucket(ctx, client, cfg) {
		return t.rep
	}
	t.writeReadDelete(ctx, client, cfg)
	return t.rep
}

type s3Test struct {
	rep S3TestReport
}

func (t *s3Test) add(step S3Step, outcome S3Outcome, reason, detail string) {
	t.rep.Steps = append(t.rep.Steps, S3StepResult{Step: step, Outcome: outcome, Reason: reason, Detail: detail})
}

func (t *s3Test) fail(step S3Step, err error) {
	reason, detail := classifyS3(err)
	t.add(step, S3Failed, reason, detail)
}

// skipRest marks from and every later step skipped (from fails with err
// when there is one).
func (t *s3Test) skipRest(from S3Step, err error) {
	all := []S3Step{S3StepReach, S3StepClock, S3StepCredentials, S3StepBucket, S3StepWrite, S3StepRead, S3StepDelete}
	on := false
	for _, st := range all {
		if st == from {
			on = true
			if err != nil {
				t.fail(st, err)
				continue
			}
		}
		if on {
			t.add(st, S3Skipped, "", "")
		}
	}
}

// reach sends an unsigned GET to the bucket: any S3 answers it, with an
// error (403 or 404) in S3's XML or with S3's request id header. It returns
// the answer's Date header, read against the middle of the exchange.
func (t *s3Test) reach(ctx context.Context, cfg S3Config, p s3Probe) (time.Time, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s3BucketURL(cfg), nil)
	if err != nil {
		t.add(S3StepReach, S3Failed, S3ReasonOther, err.Error())
		return time.Time{}, false
	}
	client := &http.Client{
		Transport:     p.rt,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	sent := p.now()
	resp, err := client.Do(req)
	if err != nil {
		t.fail(S3StepReach, err)
		return time.Time{}, false
	}
	defer resp.Body.Close() //nolint:errcheck // read only
	got := p.now()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if !looksLikeS3(resp, body) {
		t.add(S3StepReach, S3Failed, S3ReasonNotS3, fmt.Sprintf("HTTP %d", resp.StatusCode))
		return time.Time{}, false
	}
	t.add(S3StepReach, S3OK, "", "")
	date, err := http.ParseTime(resp.Header.Get("Date"))
	if err != nil {
		return time.Time{}, true
	}
	// The Date header drops the fraction of a second: +0.5 s centres it.
	local := sent.Add(got.Sub(sent) / 2)
	t.rep.ClockSkew = date.Add(500 * time.Millisecond).Sub(local).Round(time.Second)
	t.rep.ClockKnown = true
	return date, true
}

// s3BucketURL is the bucket's URL, path style or virtual host.
func s3BucketURL(cfg S3Config) string {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return cfg.Endpoint
	}
	if cfg.PathStyle {
		u.Path = "/" + cfg.Bucket + "/"
	} else {
		u.Host = cfg.Bucket + "." + u.Host
		u.Path = "/"
	}
	return u.String()
}

// looksLikeS3 reports whether an answer comes from an S3 service: its
// request id header, or an S3 XML document.
func looksLikeS3(resp *http.Response, body []byte) bool {
	h := resp.Header
	if h.Get("X-Amz-Request-Id") != "" || h.Get("X-Amz-Id-2") != "" {
		return true
	}
	b := string(body)
	return strings.Contains(b, "<Error>") && strings.Contains(b, "<Code>") ||
		strings.Contains(b, "<ListBucketResult")
}

// clock reports the clock step from reach's answer.
func (t *s3Test) clock(date time.Time, reached bool) {
	switch {
	case !reached:
		t.add(S3StepClock, S3Skipped, "", "")
	case !t.rep.ClockKnown:
		t.add(S3StepClock, S3Failed, S3ReasonNoDate, "no Date header")
	default:
		t.add(S3StepClock, S3OK, "", "")
	}
}

// credentialsAndBucket lists the test prefix of the bucket, signed: the
// keys are checked before the bucket, so the error says which is wrong.
// A key that may not list the bucket can still use its objects: the next
// steps decide.
func (t *s3Test) credentialsAndBucket(ctx context.Context, client *minio.Client, cfg S3Config) bool {
	var err error
	for obj := range client.ListObjects(ctx, cfg.Bucket, minio.ListObjectsOptions{Prefix: cfg.Prefix + S3TestPrefix, MaxKeys: 1}) {
		err = obj.Err
		break
	}
	reason, detail := "", ""
	if err != nil {
		reason, detail = classifyS3(err)
	}
	switch reason {
	case "":
		t.add(S3StepCredentials, S3OK, "", "")
		t.add(S3StepBucket, S3OK, "", "")
		return true
	case S3ReasonDenied:
		t.add(S3StepCredentials, S3OK, "", "")
		t.add(S3StepBucket, S3OK, "", "listing denied: "+detail)
		t.rep.ListDenied = true
		return true
	case S3ReasonNoBucket, S3ReasonWrongRegion:
		t.add(S3StepCredentials, S3OK, "", "")
		t.add(S3StepBucket, S3Failed, reason, detail)
		t.skipRest(S3StepWrite, nil)
		return false
	}
	t.add(S3StepCredentials, S3Failed, reason, detail)
	t.skipRest(S3StepBucket, nil)
	return false
}

// writeReadDelete writes a random object under S3TestPrefix, reads it back
// and deletes it. Once written, it is deleted whatever happens to the read.
func (t *s3Test) writeReadDelete(ctx context.Context, client *minio.Client, cfg S3Config) {
	name := cfg.Prefix + S3TestPrefix + uuid.NewString()
	data := make([]byte, s3TestObjectSize)
	_, _ = rand.Read(data)
	info, err := client.PutObject(ctx, cfg.Bucket, name, bytes.NewReader(data), int64(len(data)),
		minio.PutObjectOptions{ContentType: "application/octet-stream"})
	if err != nil {
		t.fail(S3StepWrite, err)
		t.skipRest(S3StepRead, nil)
		return
	}
	t.add(S3StepWrite, S3OK, "", "")

	switch got, err := readS3(ctx, client, cfg.Bucket, name); {
	case err != nil:
		t.fail(S3StepRead, err)
	case !bytes.Equal(got, data):
		t.add(S3StepRead, S3Failed, S3ReasonMismatch, fmt.Sprintf("read %d bytes, wrote %d", len(got), len(data)))
	default:
		t.add(S3StepRead, S3OK, "", "")
	}

	// Deleted even when the test ran out of time; in a versioned bucket, by
	// the version id the write answered, so that nothing of it stays.
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	kept, err := removeWritten(dctx, client, cfg.Bucket, name, []string{info.VersionID})
	t.rep.TestObjectKept = kept
	if err != nil {
		t.fail(S3StepDelete, err)
		return
	}
	t.add(S3StepDelete, S3OK, "", "")
}

func readS3(ctx context.Context, client *minio.Client, bucket, name string) ([]byte, error) {
	body, _, _, err := minio.Core{Client: client}.GetObject(ctx, bucket, name, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer body.Close() //nolint:errcheck // read only
	return io.ReadAll(io.LimitReader(body, s3TestObjectSize+1))
}
