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

// switchToken reads back the sweep token the switch wrote in the fence of
// the old storage (writeFence): "" when the storage cannot read a fence
// back. markStorageAtStart renews the database's token at each start, on
// the current storage only: after a restart (an upgrade, a reboot) between
// the switch and the erase, the marker left on the old storage still holds
// the token of the switch, and only the fence still names it (C1 of the
// second real test, 2026-12-13). ErrNotFound: the fence is gone.
func switchToken(ctx context.Context, f storage.Fencer, name string) (string, error) {
	r, ok := f.(storage.FenceReader)
	if !ok {
		return "", nil
	}
	b, err := r.ReadFence(ctx, name)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// ourMarker tells whether the sweep marker body of the old storage is this
// database's: it holds the current token (a roll of the marker that met
// the switch, or no restart since), or the token of the switch read in the
// fence (atSwitch, never matched when empty). Any other token is another
// installation's, which may sweep the old storage: old_in_use.
func ourMarker(body, current, atSwitch string) bool {
	return body == current || atSwitch != "" && body == atSwitch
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
