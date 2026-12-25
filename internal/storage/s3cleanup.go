package storage

import (
	"context"

	"github.com/minio/minio-go/v7"
)

// removeWritten deletes the object name that this process has just written,
// by the version ids its writes answered (versions, "" left out): in a
// versioned bucket nothing of it is left, and no delete marker is made.
// Only that exact key and those ids are deleted: never a listing followed
// by deletions, which could reach an object that is not the caller's
// (another test object, a file). Without any version id (a bucket never
// versioned) it is a plain delete.
//
// When the service refuses to delete a version (AccessDenied: no
// s3:DeleteObjectVersion), a plain delete hides the object, which stays in
// the bucket as a noncurrent version with a delete marker: kept reports it,
// and err is nil when that plain delete succeeded.
func removeWritten(ctx context.Context, c *minio.Client, bucket, name string, versions []string) (kept bool, err error) {
	for _, v := range versions {
		if v == "" {
			continue
		}
		err := c.RemoveObject(ctx, bucket, name, minio.RemoveObjectOptions{VersionID: v})
		if err == nil {
			continue
		}
		if minio.ToErrorResponse(err).Code != "AccessDenied" {
			return false, err
		}
		return true, c.RemoveObject(ctx, bucket, name, minio.RemoveObjectOptions{})
	}
	for _, v := range versions {
		if v != "" {
			return false, nil
		}
	}
	return false, c.RemoveObject(ctx, bucket, name, minio.RemoveObjectOptions{})
}
