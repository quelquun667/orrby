package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// guardsTimeout bounds the probe of the bucket's guards (a few requests).
const guardsTimeout = 30 * time.Second

// BucketGuards says what the bucket keeps of the objects it replaces (V1):
// its versioning, Object Lock and replication, each "unknown" when the
// service refuses to say (AccessDenied, NotImplemented) or fails; and,
// for a bucket with versioning only, whether a version can be deleted for
// good (a probe object written twice, its first version deleted).
func (s *S3) BucketGuards(ctx context.Context) BucketGuards {
	ctx, cancel := context.WithTimeout(ctx, guardsTimeout)
	defer cancel()
	g := BucketGuards{
		Versioning: filecrypt.VersioningUnknown, ObjectLock: filecrypt.SettingUnknown, Replication: filecrypt.SettingUnknown,
	}
	if v, err := s.client.GetBucketVersioning(ctx, s.cfg.Bucket); err == nil {
		switch {
		case v.Enabled():
			g.Versioning = filecrypt.VersioningEnabled
		case v.Suspended():
			g.Versioning = filecrypt.VersioningSuspended
		default:
			g.Versioning = filecrypt.VersioningOff
		}
	}
	lock, _, _, _, err := s.client.GetObjectLockConfig(ctx, s.cfg.Bucket)
	switch {
	case err == nil && lock == "Enabled":
		g.ObjectLock = filecrypt.SettingOn
	case err == nil, minio.ToErrorResponse(err).Code == "ObjectLockConfigurationNotFoundError":
		g.ObjectLock = filecrypt.SettingOff
	}
	// minio-go answers a bucket without replication with an empty config.
	if rep, err := s.client.GetBucketReplication(ctx, s.cfg.Bucket); err == nil {
		g.Replication = filecrypt.SettingOff
		if len(rep.Rules) > 0 {
			g.Replication = filecrypt.SettingOn
		}
	}
	if g.Versioning == filecrypt.VersioningEnabled || g.Versioning == filecrypt.VersioningSuspended {
		g.CanDeleteVersions = s.probeVersionDelete(ctx)
	}
	return g
}

// probeVersionDelete writes <prefix>.orrby-probe-<hex> twice, deletes its
// first version by its id, then every version of it: true when the first
// deletion succeeds.
func (s *S3) probeVersionDelete(ctx context.Context) bool {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	name := s.cfg.Prefix + ".orrby-probe-" + hex.EncodeToString(b)
	defer s.removeAllVersions(context.WithoutCancel(ctx), name)
	var first string
	for i := range 2 {
		info, err := s.client.PutObject(ctx, s.cfg.Bucket, name, bytes.NewReader([]byte("orrby")), 5,
			minio.PutObjectOptions{ContentType: "application/octet-stream"})
		if err != nil {
			return false
		}
		if i == 0 {
			first = info.VersionID
		}
	}
	if first == "" {
		// Versioning suspended: what is written now is the "null" version.
		first = "null"
	}
	return s.client.RemoveObject(ctx, s.cfg.Bucket, name, minio.RemoveObjectOptions{VersionID: first}) == nil
}

// removeAllVersions deletes every version and delete marker of the object
// name, as far as the service allows.
func (s *S3) removeAllVersions(ctx context.Context, name string) {
	ctx, cancel := context.WithTimeout(ctx, guardsTimeout)
	defer cancel()
	for obj := range s.client.ListObjects(ctx, s.cfg.Bucket, minio.ListObjectsOptions{Prefix: name, WithVersions: true}) {
		if obj.Err != nil {
			return
		}
		if obj.Key == name {
			_ = s.client.RemoveObject(ctx, s.cfg.Bucket, name, minio.RemoveObjectOptions{VersionID: obj.VersionID})
		}
	}
	_ = s.client.RemoveObject(ctx, s.cfg.Bucket, name, minio.RemoveObjectOptions{})
}
