package control

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
)

type renewFake struct {
	*fakeAdmin
	renewed atomic.Int32
}

func (f *renewFake) RenewSyncGeneration(context.Context, string) error {
	f.renewed.Add(1)
	return nil
}

// `orrby sync renew` asks the running Orrby for a new sync generation
// (#68): after a whole volume is put back, nothing else can see it.
func TestSyncRenew(t *testing.T) {
	dir := shortDir(t)
	fake := &renewFake{fakeAdmin: newFake()}
	srv, err := Start(Options{Path: SocketPath(dir), Admin: fake, Lang: "en",
		Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	code, out, errOut := run(dir, "", false, "sync", "renew")
	if code != ExitOK || !strings.Contains(out, "loads them again") || fake.renewed.Load() != 1 {
		t.Fatalf("sync renew = %d %q %q, %d renewals", code, out, errOut, fake.renewed.Load())
	}
	for _, args := range [][]string{{"sync"}, {"sync", "renew", "--yes"}, {"sync", "reset"}} {
		if code, _, errOut := run(dir, "", false, args...); code != ExitUsage || !strings.Contains(errOut, "orrby sync renew") {
			t.Errorf("%v = %d %q", args, code, errOut)
		}
	}
	if fake.renewed.Load() != 1 {
		t.Fatalf("%d renewals", fake.renewed.Load())
	}
}
