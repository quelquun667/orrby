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
// first version by its id: true when that deletion succeeds. The probe is
// then deleted by the ids its two writes answered (removeWritten: that key
// only, no listing), so that nothing of it stays; when the keys may not
// delete a version, it stays hidden behind a delete marker (5 bytes, two
// versions), which the caller reports.
func (s *S3) probeVersionDelete(ctx context.Context) bool {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	name := s.cfg.Prefix + ".orrby-probe-" + hex.EncodeToString(b)
	var written []string
	defer func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), guardsTimeout)
		defer cancel()
		if len(written) > 0 {
			_, _ = removeWritten(dctx, s.client, s.cfg.Bucket, name, written)
		}
	}()
	for range 2 {
		info, err := s.client.PutObject(ctx, s.cfg.Bucket, name, bytes.NewReader([]byte("orrby")), 5,
			minio.PutObjectOptions{ContentType: "application/octet-stream"})
		if err != nil {
			return false
		}
		// An empty id (versioning suspended: the "null" version) still
		// marks the object as written: removeWritten then deletes it plainly.
		written = append(written, info.VersionID)
	}
	first := written[0]
	if first == "" {
		// Versioning suspended: what is written now is the "null" version.
		first = "null"
	}
	if s.client.RemoveObject(ctx, s.cfg.Bucket, name, minio.RemoveObjectOptions{VersionID: first}) != nil {
		return false
	}
	written = written[1:]
	if first == "null" {
		// Both writes made the one "null" version, deleted now.
		written = nil
	}
	return true
}
