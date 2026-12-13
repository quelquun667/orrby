package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	mrand "math/rand/v2"
	"time"

	"github.com/minio/minio-go/v7"
)

// ProbeThroughput sends size bytes to cfg's bucket, under
// <prefix>.orrby-probe-<random> (List never sees it: not a key), deletes
// the object at once and returns the rate in bytes per second: the estimate
// of a move of the storage to this S3.
func ProbeThroughput(ctx context.Context, cfg S3Config, size int64) (float64, error) {
	if size <= 0 {
		return 0, errors.New("storage: probe of no bytes")
	}
	s, err := NewS3(cfg)
	if err != nil {
		return 0, err
	}
	var seed [32]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return 0, err
	}
	name := cfg.Prefix + ".orrby-probe-" + hex.EncodeToString(seed[:6])
	// Bytes that do not compress, so the rate is the network's.
	body := io.LimitReader(mrand.NewChaCha8(seed), size)
	start := time.Now()
	_, err = s.client.PutObject(ctx, cfg.Bucket, name, body, size, minio.PutObjectOptions{
		ContentType: "application/octet-stream", PartSize: s3PartSizeFor(size), NumThreads: s3PutThreads,
	})
	took := time.Since(start)
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s3CleanupTimeout)
	defer cancel()
	_ = s.client.RemoveIncompleteUpload(dctx, cfg.Bucket, name)
	_ = s.client.RemoveObject(dctx, cfg.Bucket, name, minio.RemoveObjectOptions{})
	if err != nil {
		return 0, s.wrap(ctx, "put", err)
	}
	return float64(size) / max(took.Seconds(), 1e-3), nil
}
