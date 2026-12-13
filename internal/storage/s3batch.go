package storage

import (
	"context"

	"github.com/minio/minio-go/v7"
)

// DeleteBatch deletes keys with DeleteObjects requests (1000 keys each, by
// minio-go). A key already gone is no error; a missing bucket is. It
// returns the first error, after trying every key.
func (s *S3) DeleteBatch(ctx context.Context, keys []string) error {
	names := make(chan minio.ObjectInfo, len(keys))
	for _, k := range keys {
		name, err := s.name(k)
		if err != nil {
			close(names)
			return err
		}
		names <- minio.ObjectInfo{Key: name}
	}
	close(names)
	var first error
	for e := range s.client.RemoveObjects(ctx, s.cfg.Bucket, names, minio.RemoveObjectsOptions{}) {
		if e.Err == nil || isS3NotFound(e.Err) && minio.ToErrorResponse(e.Err).Code != "NoSuchBucket" {
			continue
		}
		if first == nil {
			first = s.wrap(ctx, "delete", e.Err)
		}
	}
	if first == nil {
		first = ctx.Err()
	}
	return first
}
