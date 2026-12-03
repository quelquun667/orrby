package tools

import (
	"testing"
	"time"
)

// Remote tells the container (NewClient) from the Tools server inside Orrby
// (NewLocalClient) and from no client: only a container can be stopped by
// its administrator, so only it can be called "no longer needed".
func TestClientRemote(t *testing.T) {
	cfg := ClientConfig{ServiceURL: "http://orrby-tools:8081", BlobBase: "http://127.0.0.1:8090"}
	remote, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	local, err := NewLocalClient(cfg, Config{FFmpeg: "unused", FFprobe: "unused", MaxJobs: 1, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	var none *Client
	for _, tc := range []struct {
		name string
		c    *Client
		want bool
	}{{"the container", remote, true}, {"the local server", local, false}, {"no client", none, false}} {
		if got := tc.c.Remote(); got != tc.want {
			t.Errorf("%s: Remote() = %v, want %v", tc.name, got, tc.want)
		}
	}
}
