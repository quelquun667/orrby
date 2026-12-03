package addonhost

import (
	"context"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
)

// A task an addon queues during a request made with an API token of its
// owner is marked by_token (migration 00033); one queued with a session or
// outside a request is not, nor one queued with another account's token.
func TestHostTasksEnqueueMarksTheToken(t *testing.T) {
	e := taskRegistry(t)
	alex := store.User{ID: 1, Username: "alex"}
	ask := func(ctx context.Context, params string) int64 {
		id, err := e.host().Tasks().Enqueue(ctx, addon.TaskRequest{Owner: 1, Kind: "conv.image", Params: []byte(params)})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	cases := []struct {
		name string
		ctx  context.Context
		want int
	}{
		{"token", api.ContextWithAPIToken(t.Context(), alex), 1},
		{"session", api.ContextWithUser(t.Context(), alex), 0},
		{"no request", t.Context(), 0},
	}
	for i, c := range cases {
		id := ask(c.ctx, `{"n":`+string(rune('0'+i))+`}`)
		var got int
		if err := e.reg.db.QueryRowContext(t.Context(), `SELECT by_token FROM tasks WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s: by_token = %d, want %d", c.name, got, c.want)
		}
	}
}
