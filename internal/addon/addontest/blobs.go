package addontest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

// fakeBlob is one object of the in-memory Blobs.
type fakeBlob struct {
	owner addon.UserID
	data  []byte
}

var blobKey = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

// Blobs returns an in-memory store of objects: BlobQuota caps what each
// account's objects take, FreeRoom the free disk, and SaveAs adds files
// that Saved returns (Files is left as it is).
func (h *Host) Blobs() addon.Blobs { return fakeBlobs{h} }

// BlobKeys returns the keys of the objects kept, in no order.
func (h *Host) BlobKeys() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	keys := make([]string, 0, len(h.blobs))
	for k := range h.blobs {
		keys = append(keys, k)
	}
	return keys
}

// BlobReserved returns the bytes the Puts of owner still running have
// reserved, as the core does until each Put ends.
func (h *Host) BlobReserved(owner addon.UserID) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reserved[owner]
}

// reserve holds size bytes for a Put of owner until release: with the
// objects kept, the Puts still running may not pass BlobQuota, nor all of
// them FreeRoom.
func (h *Host) reserve(owner addon.UserID, size int64) (release func(), err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var all int64
	for _, n := range h.reserved {
		all += n
	}
	if quota, ok := h.BlobQuota[owner]; ok && h.blobBytesLocked(owner)+h.reserved[owner]+size > quota {
		return nil, addon.ErrQuotaExceeded
	}
	if h.FreeRoom != nil && all+size > *h.FreeRoom {
		return nil, addon.ErrDiskFull
	}
	if h.reserved == nil {
		h.reserved = map[addon.UserID]int64{}
	}
	h.reserved[owner] += size
	return func() {
		h.mu.Lock()
		if h.reserved[owner] -= size; h.reserved[owner] == 0 {
			delete(h.reserved, owner)
		}
		h.mu.Unlock()
	}, nil
}

// BlobBytes returns what owner's objects take.
func (h *Host) BlobBytes(owner addon.UserID) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.blobBytesLocked(owner)
}

func (h *Host) blobBytesLocked(owner addon.UserID) int64 {
	var n int64
	for _, b := range h.blobs {
		if b.owner == owner {
			n += int64(len(b.data))
		}
	}
	return n
}

// Saved returns the files SaveAs added, with their content.
func (h *Host) Saved() map[string]SavedFile {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]SavedFile, len(h.saved))
	for k, v := range h.saved {
		out[k] = v
	}
	return out
}

// SavedFile is a file SaveAs added.
type SavedFile struct {
	Node    addon.Node
	Content []byte
}

type fakeBlobs struct{ h *Host }

// OnBlobDelete makes Blobs().Delete call fn with its key first, before it
// deletes anything and without the Host's lock: a test sees there in what
// state the addon deletes an object. Nil removes it.
func (h *Host) OnBlobDelete(fn func(key string)) {
	h.mu.Lock()
	h.onDelete = fn
	h.mu.Unlock()
}

// savedKey is the file SaveAs made of a key, for its owner.
type savedKey struct {
	owner  addon.UserID
	nodeID string
}

func (b fakeBlobs) Room(_ context.Context, owner addon.UserID) (int64, bool, error) {
	h := b.h
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.Accounts[owner]; !ok {
		return 0, false, addon.ErrNotFound
	}
	quota, ok := h.BlobQuota[owner]
	if !ok {
		return 0, false, nil
	}
	return max(0, quota-h.blobBytesLocked(owner)), true, nil
}

func (b fakeBlobs) Put(ctx context.Context, owner addon.UserID, key string, r io.Reader, size int64) error {
	if !blobKey.MatchString(key) || size < 0 {
		return fmt.Errorf("key %q: %w", key, addon.ErrInvalidRequest)
	}
	left, limited, err := b.Room(ctx, owner)
	if err != nil {
		return err
	}
	if limited && size > left {
		return addon.ErrQuotaExceeded
	}
	if err := b.h.RequireRoom(ctx, size); err != nil {
		return err
	}
	release, err := b.h.reserve(owner, size)
	if err != nil {
		return err
	}
	defer release()
	data, err := io.ReadAll(io.LimitReader(r, size+1))
	if err != nil {
		return err
	}
	if int64(len(data)) != size {
		return addon.ErrSizeMismatch
	}
	h := b.h
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.blobs[key]; ok {
		return addon.ErrExists
	}
	if quota, ok := h.BlobQuota[owner]; ok && h.blobBytesLocked(owner)+size > quota {
		return addon.ErrQuotaExceeded
	}
	if h.blobs == nil {
		h.blobs = map[string]fakeBlob{}
	}
	h.blobs[key] = fakeBlob{owner: owner, data: data}
	delete(h.savedAs, key)
	return nil
}

func (b fakeBlobs) PutNode(ctx context.Context, owner addon.UserID, key, nodeID string) error {
	h := b.h
	n, ok := h.Files[nodeID]
	if !ok || n.IsDir || n.Trashed || !access.Allows(h.level(owner, nodeID), access.View) {
		return fmt.Errorf("node %s: %w", nodeID, addon.ErrNotFound)
	}
	content := h.Content[nodeID]
	return b.Put(ctx, owner, key, bytes.NewReader(content), int64(len(content)))
}

func (b fakeBlobs) Open(_ context.Context, key string) (io.ReadSeekCloser, int64, error) {
	h := b.h
	h.mu.Lock()
	defer h.mu.Unlock()
	blob, ok := h.blobs[key]
	if !ok {
		return nil, 0, fmt.Errorf("object %s: %w", key, addon.ErrNotFound)
	}
	return blobReader{bytes.NewReader(blob.data)}, int64(len(blob.data)), nil
}

type blobReader struct{ *bytes.Reader }

func (blobReader) Close() error { return nil }

func (b fakeBlobs) Delete(_ context.Context, key string) error {
	h := b.h
	h.mu.Lock()
	hook := h.onDelete
	h.mu.Unlock()
	if hook != nil {
		hook(key)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.BlobDeleteErr != nil {
		return h.BlobDeleteErr
	}
	delete(h.blobs, key)
	delete(h.savedAs, key)
	return nil
}

func (b fakeBlobs) Keys(context.Context) ([]string, error) {
	keys := b.h.BlobKeys()
	sort.Strings(keys)
	return keys, nil
}

func (b fakeBlobs) SaveAs(_ context.Context, owner addon.UserID, key, folderID, name string) (addon.Node, error) {
	h := b.h
	if name == "" || strings.ContainsAny(name, "/\\") {
		return addon.Node{}, fmt.Errorf("name %q: %w", name, addon.ErrInvalidRequest)
	}
	spaceID := int64(1)
	if folderID != "" {
		f, ok := h.Files[folderID]
		lvl := h.level(owner, folderID)
		if !ok || !f.IsDir || f.Trashed || !access.Allows(lvl, access.List) && !access.Allows(lvl, access.Upload) {
			return addon.Node{}, fmt.Errorf("folder %s: %w", folderID, addon.ErrNotFound)
		}
		if !access.Allows(lvl, access.Upload) {
			return addon.Node{}, fmt.Errorf("folder %s: %w", folderID, addon.ErrForbidden)
		}
		spaceID = f.SpaceID
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	blob, ok := h.blobs[key]
	if !ok {
		if sk, ok := h.savedAs[key]; ok && sk.owner == owner {
			return h.saved[sk.nodeID].Node, nil
		}
		return addon.Node{}, fmt.Errorf("object %s: %w", key, addon.ErrNotFound)
	}
	taken := map[string]bool{}
	for _, n := range h.Files {
		if n.ParentID == folderID && !n.Trashed {
			taken[strings.ToLower(n.Name)] = true
		}
	}
	for _, s := range h.saved {
		if s.Node.ParentID == folderID {
			taken[strings.ToLower(s.Node.Name)] = true
		}
	}
	final := name
	ext := path.Ext(name)
	for i := 2; taken[strings.ToLower(final)]; i++ {
		final = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
	}
	h.nextID++
	n := addon.Node{ID: fmt.Sprintf("saved-%d", h.nextID), SpaceID: spaceID, ParentID: folderID, Name: final,
		Size: int64(len(blob.data)), Modified: h.Now()}
	if h.saved == nil {
		h.saved = map[string]SavedFile{}
	}
	h.saved[n.ID] = SavedFile{Node: n, Content: blob.data}
	delete(h.blobs, key)
	if h.savedAs == nil {
		h.savedAs = map[string]savedKey{}
	}
	h.savedAs[key] = savedKey{owner: owner, nodeID: n.ID}
	return n, nil
}
