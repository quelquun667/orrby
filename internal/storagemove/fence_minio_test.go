package storagemove

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"

	"github.com/quelquun667/orrby/internal/db/store"
)

// eraseS3 runs the erase of the old S3 to its end.
func eraseS3(t *testing.T, v *env) store.StorageMove {
	t.Helper()
	if _, err := v.e.EraseOld(v.ctx, 1); err != nil {
		t.Fatal(err)
	}
	return v.run(func(x store.StorageMove) bool {
		return x.State == string(OldDeleted) || x.State == string(Switched) && x.Reason != ""
	})
}

func (m minioSide) names(t *testing.T, v *env, b string) []string {
	t.Helper()
	var names []string
	for o := range m.admin.ListObjects(v.ctx, b, minio.ListObjectsOptions{Recursive: true}) {
		if o.Err != nil {
			t.Fatal(o.Err)
		}
		names = append(names, o.Key)
	}
	return names
}

// TestMoveEraseOldS3ForeignSameSecond: a key another installation writes
// under the old prefix right after the switch, most often in the same
// second: old_in_use, nothing erased (D-1). The fence gap is Orrby's.
func TestMoveEraseOldS3ForeignSameSecond(t *testing.T) {
	m := minioFor(t)
	b := m.bucket(t)
	v := m.s3Env(t, m.loc(b, "p/"))
	v.e.t.fenceGap = defaultTuning().fenceGap
	seed(v, 10, false)
	v.start()
	sw := v.run(in(Switched))
	if _, err := m.admin.PutObject(v.ctx, b, "p/"+uuid.NewString(), strings.NewReader("another installation"), -1, minio.PutObjectOptions{}); err != nil {
		t.Fatal(err)
	}
	mv := eraseS3(t, v)
	if mv.State != string(Switched) || mv.Reason != "old_in_use" {
		t.Fatalf("state %q, reason %q", mv.State, mv.Reason)
	}
	if got := m.names(t, v, b); len(got) != 12 { // 10 keys, the foreign one, the fence
		t.Fatalf("the old bucket holds %v", got)
	}
	if sw.FenceName == "" {
		t.Fatal("no fence named in the row")
	}
}

// TestMoveEraseOldS3NoPrefixForeign: an old S3 without a prefix lists whole
// for the check. A new key of another installation, or another
// application's object, written after the switch: old_in_use and nothing
// erased. Nothing written: the erase goes, the fence last, and the bucket
// is empty (D-1).
func TestMoveEraseOldS3NoPrefixForeign(t *testing.T) {
	m := minioFor(t)
	for _, foreign := range []string{"key", "photos/cat.jpg", ""} {
		t.Run("foreign="+foreign, func(t *testing.T) {
			b := m.bucket(t)
			v := m.s3Env(t, m.loc(b, ""))
			v.e.t.fenceGap = defaultTuning().fenceGap
			seed(v, 10, false)
			v.start()
			v.run(in(Switched))
			name := foreign
			if foreign == "key" {
				name = uuid.NewString()
			}
			if name != "" {
				if _, err := m.admin.PutObject(v.ctx, b, name, strings.NewReader("not Orrby's"), -1, minio.PutObjectOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			mv := eraseS3(t, v)
			got := m.names(t, v, b)
			if name == "" {
				if mv.State != string(OldDeleted) || len(got) != 0 {
					t.Fatalf("state %q, reason %q, left %v", mv.State, mv.Reason, got)
				}
				return
			}
			if mv.State != string(Switched) || mv.Reason != "old_in_use" {
				t.Fatalf("state %q, reason %q", mv.State, mv.Reason)
			}
			// The 10 keys, the foreign object and the fence.
			if len(got) != 12 || v.moveKeys(mv.ID) != 10 {
				t.Fatalf("the old bucket holds %v", got)
			}
		})
	}
}
