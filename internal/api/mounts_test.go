package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// TestPhase3bisContractShapes pins the JSON names web/src/lib/api/types.ts
// relies on (AdminMount, MountScan, AddMountRequest...).
func TestPhase3bisContractShapes(t *testing.T) {
	for _, tc := range []struct {
		name string
		v    any
		want string
	}{
		{"mount scan", mountScanJSON{Error: "io", Problem: space.RootMissing}, "bytes dirs error files finishedAt problem skipped startedAt state watch"},
		{"space scan", spaceScanJSON{}, "files state"},
		{"space", spaceJSON{Scan: &spaceScanJSON{}}, "access history id kind name quotaBytes readOnly scan usedBytes"},
		{"mount access", mountAccessJSON{}, "level userId"},
		{"admin mount", adminMountJSON{}, "access id name path readOnly scan showHidden"},
		{"available mount", availableMountJSON{Problem: space.RootIsData, Mounted: 1}, "mountedSpaceId name path problem readOnlyFs"},
		{"add mount", addMountRequest{}, "access name path readOnly showHidden"},
		{"update mount", updateMountRequest{}, "access name readOnly showHidden"},
		{"remove mount", removeMountRequest{}, "confirm"},
		{"rescan", rescanRequest{}, "confirmEmpty"},
		{"mount response", mountResponse{}, "mount"},
	} {
		if got := strings.Join(jsonKeys(t, tc.v), " "); got != tc.want {
			t.Errorf("%s: keys %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestMountError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{space.ErrOffline, "space_offline"},
		{errors.Join(space.ErrReadOnlyFS, errors.New("EROFS")), "mount_read_only_fs"},
		{space.ErrReadOnly, "forbidden"},
		{space.ErrExists, "validation"},
		{space.ErrNotFound, "not_found"},
		{space.ErrNotImplemented, "not_implemented"},
	} {
		if ae := mountError(tc.err); ae == nil || ae.code != tc.code {
			t.Errorf("mountError(%v) = %v, want %s", tc.err, ae, tc.code)
		}
	}
	if mountError(errors.New("disk on fire")) != nil {
		t.Error("an unknown error became a refusal instead of an internal error")
	}
	if confirmRemoval(removeMountRequest{Confirm: "films"}, "Films") == nil {
		t.Error("removal confirmed with the wrong case")
	}
	if confirmRemoval(removeMountRequest{Confirm: "Films"}, "Films") != nil {
		t.Error("removal refused with the exact name")
	}
}
