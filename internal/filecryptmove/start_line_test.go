package filecryptmove

import (
	"testing"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/filecrypt"
)

// startLine is the details of the last line of action a.
func (h *fakeHost) startLine(a audit.Action) map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.events) - 1; i >= 0; i-- {
		if h.events[i].Action == a {
			return h.events[i].Details
		}
	}
	return nil
}

// TestStartLineFacts (contract "Le journal"): the engine writes the line
// storage.files_encryption_started itself, with the versioning and the
// number of warnings it is given; without them, the versioning is
// "unknown" and no warning is counted. The decryption's line has neither.
func TestStartLineFacts(t *testing.T) {
	v := newEnv(t)
	facts := StartFacts{Versioning: filecrypt.VersioningSuspended, Warnings: 2}
	if err := v.e.StartWith(v.ctx, filecrypt.StateEncrypting, true, facts); err != nil {
		t.Fatal(err)
	}
	d := v.h.startLine(audit.StorageFilesEncryptionStarted)
	if d == nil || d["versioning"] != "suspended" || d["warnings"] != 2 || d["objects"] != int64(0) {
		t.Fatalf("start line %v, want versioning suspended, 2 warnings, 0 objects", d)
	}
	if err := v.e.Disable(v.ctx); err != nil {
		t.Fatal(err)
	}
	d = v.h.startLine(audit.StorageFilesDecryptionStarted)
	if _, ok := d["versioning"]; d == nil || ok {
		t.Fatalf("decryption line %v, want objects and bytes only", d)
	}
	if _, ok := d["warnings"]; ok {
		t.Fatalf("decryption line %v, want no warnings", d)
	}

	w := newEnv(t)
	if err := w.e.Start(w.ctx, filecrypt.StateEncrypting, false); err != nil {
		t.Fatal(err)
	}
	d = w.h.startLine(audit.StorageFilesEncryptionStarted)
	if d == nil || d["versioning"] != "unknown" || d["warnings"] != 0 {
		t.Fatalf("start line without facts %v, want versioning unknown, 0 warnings", d)
	}
}
