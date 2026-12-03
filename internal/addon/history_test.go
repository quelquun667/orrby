package addon_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestNodeViewJSONIsAFileNode pins the JSON of NodeView to the core's node
// answers (nodeJSON in internal/api/files_common.go, FileNode in types.ts):
// the history addon sends it as it is, so the screens read it as any node.
func TestNodeViewJSONIsAFileNode(t *testing.T) {
	at := time.Date(2026, 11, 19, 14, 30, 5, 999, time.FixedZone("x", 3600))
	cases := []struct {
		name string
		v    addon.NodeView
		want string
	}{
		{"file at the root", addon.NodeView{
			Node:    addon.Node{ID: "f1", SpaceID: 2, Name: "a.txt", Size: 5, MIME: "text/plain", Modified: at},
			Created: at, Thumbnail: "none", ChildCount: 9,
		}, `{"id":"f1","spaceId":2,"parentId":null,"name":"a.txt","isDir":false,"size":5,"mime":"text/plain",` +
			`"createdAt":"2026-11-19T13:30:05Z","modifiedAt":"2026-11-19T13:30:05Z","thumbnail":"none","favorite":false,"linkedByMe":false}`},
		{"folder", addon.NodeView{
			Node:    addon.Node{ID: "d1", SpaceID: 2, ParentID: "p", Name: "D", IsDir: true, Modified: at},
			Created: at, Thumbnail: "none", Favorite: true, LinkedByMe: true,
		}, `{"id":"d1","spaceId":2,"parentId":"p","name":"D","isDir":true,"size":0,"mime":"",` +
			`"createdAt":"2026-11-19T13:30:05Z","modifiedAt":"2026-11-19T13:30:05Z","childCount":0,"thumbnail":"none","favorite":true,"linkedByMe":true}`},
	}
	for _, c := range cases {
		got, err := json.Marshal(c.v)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if string(got) != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}
