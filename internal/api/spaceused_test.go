package api

import (
	"net/http"
	"strconv"
	"testing"
	"time"
)

// usedWorld is searchWorld with a server that waits for the passes as long
// as they take (each is bounded by storageComputeTimeout): a figure never
// depends on how fast the machine runs the tests.
func usedWorld(t *testing.T) *filesTest {
	t.Helper()
	f := searchWorld(t)
	f.srv.usedBytesWait = time.Minute
	return f
}

// usedSpace is a space as GET /home and GET /spaces show it, for usedBytes.
type usedSpace struct {
	ID        int64  `json:"id"`
	UsedBytes *int64 `json:"usedBytes"`
}

// usedOf reads usedBytes of one space: -1 when the space is missing, -2 when
// the figure is null.
func usedOf(spaces []usedSpace, id int64) int64 {
	for _, s := range spaces {
		if s.ID == id {
			if s.UsedBytes == nil {
				return -2
			}
			return *s.UsedBytes
		}
	}
	return -1
}

func homeUsed(t *testing.T, f *filesTest, id int64) int64 {
	t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/home", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	return usedOf(decodeAs[struct {
		Spaces []usedSpace `json:"spaces"`
	}](t, rec).Spaces, id)
}

func spacesUsed(t *testing.T, f *filesTest, cookie *http.Cookie, id int64) int64 {
	t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(cookie))
	wantStatus(t, rec, http.StatusOK)
	return usedOf(decodeAs[struct {
		Spaces []usedSpace `json:"spaces"`
	}](t, rec).Spaces, id)
}

// listingUsed is usedBytes of the space object of a root listing.
func listingUsed(t *testing.T, f *filesTest, id int64) int64 {
	t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/spaces/"+strconv.FormatInt(id, 10)+"/children", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	return usedOf([]usedSpace{decodeAs[struct {
		Space usedSpace `json:"space"`
	}](t, rec).Space}, id)
}

// Alex reads the root of Team, but a hidden folder of it is closed to him: it
// holds 1,000,000 bytes, and the space he can browse holds 7. Neither /home
// nor /spaces may say more than what the Storage page says.
func TestUsedBytesCountsOnlyWhatTheCallerReaches(t *testing.T) {
	t.Parallel()
	f := usedWorld(t)
	f.exec(`UPDATE nodes SET size = 1000000 WHERE id = 't-hidden-f'`)
	f.exec(`UPDATE nodes SET size = 7 WHERE id = 't-open'`)

	rec := f.do(http.MethodGet, "/api/v1/storage/report?space=700", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	if rep := decodeAs[struct {
		TotalBytes int64 `json:"totalBytes"`
	}](t, rec); rep.TotalBytes != 7 {
		t.Fatalf("the Storage report counts %d, want 7", rep.TotalBytes)
	}
	if got := homeUsed(t, f, 700); got != 7 {
		t.Errorf("GET /home: usedBytes of Team = %d, want 7", got)
	}
	if got := spacesUsed(t, f, f.alexC, 700); got != 7 {
		t.Errorf("GET /spaces: usedBytes of Team = %d, want 7", got)
	}

	// Something new in the hidden folder does not move Alex's figure.
	f.addNode("t-hidden-g", 700, "t-hidden", "payroll.xlsx", false)
	f.exec(`UPDATE nodes SET size = 4242 WHERE id = 't-hidden-g'`)
	f.srv.storageMemo.forget(f.alex.ID)
	if got := spacesUsed(t, f, f.alexC, 700); got != 7 {
		t.Errorf("GET /spaces after a file in the hidden folder: %d, want 7", got)
	}

	// The admin reaches everything: the raw total.
	if got := spacesUsed(t, f, f.adminC, 700); got != 1_004_249 {
		t.Errorf("admin: usedBytes of Team = %d, want 1004249", got)
	}
}

// A space nothing narrows keeps its raw total, trash included.
func TestUsedBytesRawWhenNothingIsNarrowed(t *testing.T) {
	t.Parallel()
	f := usedWorld(t)
	f.exec(`UPDATE nodes SET inherit_acl = 1, hidden_without_access = 0 WHERE id = 't-hidden'`)
	f.exec(`UPDATE nodes SET size = 1000000 WHERE id = 't-hidden-f'`)
	f.exec(`UPDATE nodes SET size = 7 WHERE id = 't-open'`)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 't-open'`)
	if got := spacesUsed(t, f, f.alexC, 700); got != 1_000_007 {
		t.Errorf("usedBytes = %d, want the raw 1000007 (trash included)", got)
	}
	if got := homeUsed(t, f, 700); got != 1_000_007 {
		t.Errorf("home usedBytes = %d, want the raw 1000007", got)
	}
}

// A drop box (a folder that breaks inheritance and grants drop) is out of
// reach: what is in it is not Alex's to measure.
func TestUsedBytesLeavesOutADropBox(t *testing.T) {
	t.Parallel()
	f := usedWorld(t)
	f.exec(`UPDATE nodes SET hidden_without_access = 0 WHERE id = 't-hidden'`)
	f.exec(`UPDATE nodes SET size = 7 WHERE id = 't-open'`)
	f.exec(`UPDATE nodes SET size = 900 WHERE id = 't-hidden-f'`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (700, 't-hidden', 'user', ?, 'drop')`, f.alex.ID)
	if got := spacesUsed(t, f, f.alexC, 700); got != 7 {
		t.Errorf("usedBytes = %d, want 7 (the drop box is not counted)", got)
	}
}

// Drop only at the root: the space is listed, with no figure.
func TestUsedBytesNullForADropRoot(t *testing.T) {
	t.Parallel()
	f := usedWorld(t)
	f.exec(`UPDATE acl_entries SET level = 'drop' WHERE space_id = 700 AND node_id IS NULL`)
	f.exec(`UPDATE nodes SET size = 7 WHERE id = 't-open'`)
	if got := spacesUsed(t, f, f.alexC, 700); got != -2 {
		t.Errorf("usedBytes = %d, want null", got)
	}
}

// A mounted space that hides its dot names is narrowed by the first of them;
// once it shows them, nothing is.
func TestUsedBytesOfAMountedSpaceHidingDotNames(t *testing.T) {
	t.Parallel()
	f := usedWorld(t)
	m := f.mountedSpace
	f.exec(`UPDATE nodes SET size = 50 WHERE id = 'm-file'`)
	f.exec(`UPDATE nodes SET size = 1000 WHERE id = 'm-dot'`)
	if got := spacesUsed(t, f, f.alexC, m); got != 50 {
		t.Errorf("dot names hidden: usedBytes = %d, want 50", got)
	}
	f.exec(`UPDATE mounts SET show_hidden = 1 WHERE space_id = ?`, m)
	f.srv.storageMemo.forget(f.alex.ID)
	if got := spacesUsed(t, f, f.alexC, m); got != 1050 {
		t.Errorf("dot names shown: usedBytes = %d, want 1050", got)
	}
}

// A pass cut short by its reading budget gives no figure: a partial sum is
// never shown as a total.
func TestUsedBytesNullWhenThePassIsPartial(t *testing.T) {
	t.Parallel()
	f := usedWorld(t)
	f.exec(`UPDATE nodes SET size = 7 WHERE id = 't-open'`)
	f.srv.storageBudget = time.Nanosecond
	if got := spacesUsed(t, f, f.alexC, 700); got != -2 {
		t.Errorf("usedBytes = %d, want null", got)
	}
}

// The listing of a folder never waits for a pass: it shows a figure only once
// one is kept (here, by GET /spaces).
func TestUsedBytesOfAListingUsesOnlyAKeptPass(t *testing.T) {
	t.Parallel()
	f := usedWorld(t)
	f.exec(`UPDATE nodes SET size = 7 WHERE id = 't-open'`)
	f.exec(`UPDATE nodes SET size = 1000000 WHERE id = 't-hidden-f'`)
	if got := listingUsed(t, f, 700); got != -2 {
		t.Errorf("listing before any pass: usedBytes = %d, want null", got)
	}
	if n := len(f.srv.storageMemo.m); n != 0 {
		t.Errorf("a listing started %d passes, want none", n)
	}
	if got := spacesUsed(t, f, f.alexC, 700); got != 7 {
		t.Fatalf("GET /spaces: %d, want 7", got)
	}
	if got := listingUsed(t, f, 700); got != 7 {
		t.Errorf("listing after a pass: usedBytes = %d, want 7", got)
	}
}
