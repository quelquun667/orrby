package storagemove

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// The fence (D-1 of the data review, owner's decision, 2026-12-13): at the
// switch, under the freeze, the engine writes on the source (the old storage
// to be) a small object whose name is never a key, with the sweep token. The
// row keeps its name. Before the old storage is erased, every object there
// is compared to the fence's ModTime, read on the same service: an object
// as recent as the fence or more was written after the switch, by something
// else (another installation restored there, another application in the
// bucket), and the erase is refused (old_in_use). No clock of Orrby's is
// compared to the service's any more.

// fenceName is the fence of move id.
func fenceName(id int64) string { return "orrby-move-fence-" + strconv.FormatInt(id, 10) }

// allNamesLister is an S3 without a prefix: the whole bucket lists, read
// only, for the check before the erase.
type allNamesLister interface {
	ListAllNames(ctx context.Context, fn func(name string, info storage.Info) error) error
}

// writeFence writes the fence of move id on st, at least fenceGap after the
// gate closed (frozenAt), and reads it back. Any error: no switch.
func (e *Engine) writeFence(ctx context.Context, st storage.Storage, id int64, frozenAt time.Time, token string) (string, error) {
	f, ok := st.(storage.Fencer)
	if !ok {
		return "", errors.New("storagemove: the source takes no fence")
	}
	if d := e.t.fenceGap - time.Since(frozenAt); d > 0 {
		t := time.NewTimer(d)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return "", ctx.Err()
		}
	}
	name := fenceName(id)
	if err := f.PutFence(ctx, name, []byte(token)); err != nil {
		return "", err
	}
	if _, err := f.StatFence(ctx, name); err != nil {
		return "", err
	}
	return name, nil
}

// readMarker reads the sweep marker on st: found false when there is none.
func readMarker(ctx context.Context, st storage.Storage) (body string, found bool, err error) {
	obj, err := st.Open(ctx, MarkerKey)
	if errors.Is(err, storage.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer func() { _ = obj.Close() }()
	b, err := io.ReadAll(io.LimitReader(obj, 256))
	if err != nil {
		return "", false, err
	}
	return strings.TrimSpace(string(b)), true, nil
}
