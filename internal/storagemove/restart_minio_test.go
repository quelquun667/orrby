package storagemove

import (
	"strings"
	"testing"

	"github.com/minio/minio-go/v7"
)

// TestMoveEraseOldS3AfterRestart: an old S3 whose marker holds the token of
// the switch, the database's token renewed since (a restart): the fence is
// read back from the service and the erase empties the prefix (C1 of the
// second real test, 2026-12-13). Another database's marker refuses, and
// the marker, the fence and the 10 keys stay.
func TestMoveEraseOldS3AfterRestart(t *testing.T) {
	m := minioFor(t)
	for _, c := range []struct{ marker, state string }{{"tok-switch", string(OldDeleted)}, {"tok-another", string(Switched)}} {
		t.Run(c.marker, func(t *testing.T) {
			b := m.bucket(t)
			v := m.s3Env(t, m.loc(b, "p/"))
			v.e.t.fenceGap = defaultTuning().fenceGap // MinIO dates to the second
			v.setting("sweep.token", "tok-switch")
			if _, err := m.admin.PutObject(v.ctx, b, "p/"+MarkerKey, strings.NewReader(c.marker), -1, minio.PutObjectOptions{}); err != nil {
				t.Fatal(err)
			}
			seed(v, 10, false)
			v.start()
			v.run(in(Switched))
			v.setting("sweep.token", "tok-restart")
			mv := eraseS3(t, v)
			got := m.names(t, v, b)
			if mv.State != c.state {
				t.Fatalf("state %q, reason %q, want %s", mv.State, mv.Reason, c.state)
			}
			if c.state == string(OldDeleted) {
				if len(got) != 0 {
					t.Fatalf("the old prefix holds %v", got)
				}
				return
			}
			// The 10 keys, the marker and the fence.
			if mv.Reason != "old_in_use" || len(got) != 12 {
				t.Fatalf("reason %q, the old bucket holds %v", mv.Reason, got)
			}
		})
	}
}
