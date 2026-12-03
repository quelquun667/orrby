package history

import (
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// The JSON of the routes (web/src/lib/api/types.ts, "Version history").
// Dates of the history are Unix seconds; those of a FileNode stay RFC 3339.

type pathItemJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// itemJSON is a HistoryItem: a FileNode without childCount, favorite and
// linkedByMe, with what it became.
type itemJSON struct {
	ID         string  `json:"id"`
	SpaceID    int64   `json:"spaceId"`
	ParentID   *string `json:"parentId"`
	Name       string  `json:"name"`
	IsDir      bool    `json:"isDir"`
	Size       int64   `json:"size"`
	Mime       string  `json:"mime"`
	CreatedAt  string  `json:"createdAt"`
	ModifiedAt string  `json:"modifiedAt"`
	Thumbnail  string  `json:"thumbnail"`
	Now        string  `json:"now"`
	NowName    string  `json:"nowName,omitempty"`
	Restorable bool    `json:"restorable"`
}

type childrenOut struct {
	At         int64           `json:"at"`
	Floor      int64           `json:"floor"`
	Folder     *addon.NodeView `json:"folder"`
	Path       []pathItemJSON  `json:"path"`
	Items      []itemJSON      `json:"items"`
	AddedSince []string        `json:"addedSince"`
}

func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func childrenJSON(f addon.HistoryFolder) childrenOut {
	out := childrenOut{At: f.At.Unix(), Floor: f.Floor.Unix(), Folder: f.Folder,
		Path: make([]pathItemJSON, 0, len(f.Path)), Items: make([]itemJSON, 0, len(f.Items)),
		AddedSince: f.AddedSince}
	if out.AddedSince == nil {
		out.AddedSince = []string{}
	}
	for _, p := range f.Path {
		out.Path = append(out.Path, pathItemJSON{ID: p.ID, Name: p.Name})
	}
	for _, it := range f.Items {
		j := itemJSON{ID: it.ID, SpaceID: it.SpaceID, Name: it.Name, IsDir: it.IsDir, Size: it.Size,
			Mime: it.MIME, CreatedAt: rfc3339(it.Created), ModifiedAt: rfc3339(it.Modified),
			Thumbnail: it.Thumbnail, Now: string(it.Now), Restorable: it.Restorable}
		if it.ParentID != "" {
			p := it.ParentID
			j.ParentID = &p
		}
		if j.Thumbnail == "" {
			j.Thumbnail = "none"
		}
		if it.Now == addon.ItemRenamed || it.Now == addon.ItemMoved {
			j.NowName = it.NowName
		}
		out.Items = append(out.Items, j)
	}
	return out
}

type byJSON struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type versionJSON struct {
	ID        string  `json:"id"`
	At        int64   `json:"at"`
	Until     *int64  `json:"until"`
	Size      int64   `json:"size"`
	SHA256    *string `json:"sha256"`
	By        *byJSON `json:"by"`
	Current   bool    `json:"current"`
	Available bool    `json:"available"`
}

type versionsJSON struct {
	Floor    int64         `json:"floor"`
	Versions []versionJSON `json:"versions"`
}

func toVersionJSON(v addon.FileVersion) versionJSON {
	j := versionJSON{ID: v.ID, At: v.At.Unix(), Until: unixOrNil(v.Until), Size: v.Size,
		Current: v.Current, Available: v.Available}
	if v.SHA256 != "" {
		s := v.SHA256
		j.SHA256 = &s
	}
	if v.By != 0 {
		j.By = &byJSON{ID: int64(v.By), Name: v.ByName}
	}
	return j
}

// unixOrNil is a date in Unix seconds, nil for the zero time.
func unixOrNil(t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	n := t.Unix()
	return &n
}

type changeJSON struct {
	At int64 `json:"at"`
	N  int   `json:"n"`
}

type activityJSON struct {
	Floor   int64        `json:"floor"`
	Changes []changeJSON `json:"changes"`
	More    bool         `json:"more"`
}

type skippedJSON struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type planJSON struct {
	Restored    int           `json:"restored"`
	Changed     int           `json:"changed"`
	Moved       int           `json:"moved"`
	Trashed     int           `json:"trashed"`
	BroughtBack int           `json:"broughtBack"`
	Skipped     []skippedJSON `json:"skipped"`
	Fingerprint string        `json:"fingerprint"`
}

func toPlanJSON(p addon.RestorePlan) planJSON {
	j := planJSON{Restored: p.Restored, Changed: p.Changed, Moved: p.Moved, Trashed: p.Trashed,
		BroughtBack: p.BroughtBack, Skipped: make([]skippedJSON, 0, len(p.Skipped)), Fingerprint: p.Fingerprint}
	for _, s := range p.Skipped {
		j.Skipped = append(j.Skipped, skippedJSON{ID: s.ID, Name: s.Name, Reason: string(s.Reason)})
	}
	return j
}

// restoreJSON is HistoryRestoreResponse: done and remaining are left out
// for a dry run, at and undo when nothing changed, undo also when the
// caller may not restore it.
type restoreJSON struct {
	Plan      planJSON        `json:"plan"`
	Node      *addon.NodeView `json:"node,omitempty"`
	At        *int64          `json:"at,omitempty"`
	Done      *int            `json:"done,omitempty"`
	Remaining *int            `json:"remaining,omitempty"`
	Undo      *undoJSON       `json:"undo,omitempty"`
}

// undoJSON is what "Undo" restores to at - 1: { nodeId } or { spaceId }.
type undoJSON struct {
	NodeID  string `json:"nodeId,omitempty"`
	SpaceID int64  `json:"spaceId,omitempty"`
}

func toRestoreJSON(res addon.RestoreResult, dryRun bool) restoreJSON {
	out := restoreJSON{Plan: toPlanJSON(res.Plan), Node: res.Node}
	if !dryRun {
		out.Done, out.Remaining = &res.Done, &res.Remaining
	}
	if !res.At.IsZero() {
		at := res.At.Unix()
		out.At = &at
		switch {
		case res.UndoNodeID != "":
			out.Undo = &undoJSON{NodeID: res.UndoNodeID}
		case res.UndoSpaceID != 0:
			out.Undo = &undoJSON{SpaceID: res.UndoSpaceID}
		}
	}
	return out
}

type versionRestoreJSON struct {
	Node addon.NodeView `json:"node"`
	At   *int64         `json:"at"`
}

type countJSON struct {
	Versions int64 `json:"versions"`
	Bytes    int64 `json:"bytes"`
}

type spaceUsageJSON struct {
	SpaceID  int64  `json:"spaceId"`
	Bytes    int64  `json:"bytes"`
	Versions *int64 `json:"versions"`
	Floor    *int64 `json:"floor"`
	CapBytes *int64 `json:"capBytes"`
}

type usageJSON struct {
	Spaces           []spaceUsageJSON `json:"spaces"`
	UnquotedBytes    *int64           `json:"unquotedBytes"`
	UnquotedMaxBytes *int64           `json:"unquotedMaxBytes"`
}
