// Package devices is the Devices addon (#247): send a file from one of my
// devices to another, at once, through the server. Every browser signed in
// to an account and open on Orrby is a device, connected by a WebSocket.
// Only a person's own devices in this version.
//
// The routes, their JSON and the WebSocket messages are fixed here and in
// web/src/lib/addons/devices/types.ts (contract of v0.5, #249).
//
// # Routes
//
// Under /api/v1/addons/devices, behind a session (Host.Caller):
//   - GET /devices: {"devices": [Device...]}, the caller's devices, online or
//     not, the one asking included;
//   - POST /devices {"id"?, "name"}: registers this browser (no id, or an id
//     that is not the caller's: a new device) or finds it again (its id,
//     kept in the browser's localStorage); 201 or 200 Device; 409
//     devices_too_many past MaxDevices; name: 1 to 60 characters, guessed by
//     the browser ("Firefox on Windows", "iPhone");
//   - PATCH /devices/{id} {"name"}: renames; DELETE /devices/{id}: forgets a
//     device (204), closes its socket and deletes the sends waiting for it;
//   - GET /ws?device={id}: the WebSocket of a device (messages below). The
//     handler checks the Origin itself (the router's same-origin check covers
//     the changes only, and an upgrade is a GET), refuses a device that is
//     not the caller's (404), and past MaxConnections sockets of one account
//     answers 429 rate_limited before the upgrade. It pings every 10 s and
//     closes a socket silent for 25 s: a closed tab ends its presence within
//     seconds. A second socket of the same device replaces the first;
//   - GET /sends?device={id}: {"incoming": [Send...], "outgoing": [Send...]},
//     the sends of that device still waiting, oldest first;
//   - POST /sends {"from", "to", "nodeId"} (a file already in Orrby: the core
//     copies it into the pending store, Host.Can read first) or {"from",
//     "to", "name", "size", "mime"} (a file from this device, then PUT
//     .../content): 201 Send; 404 for a device that is not the caller's; 413
//     quota_exceeded; 507 devices_disk_full;
//   - PUT /sends/{id}/content: the raw bytes of a file from the device,
//     Content-Length equal to "size" (400 devices_size_mismatch); the
//     deadlines of the request are lifted as for uploads; the send becomes
//     "pending" and its target is told; a PUT that receives no byte for
//     StallAfter (2 minutes) is cut, 408 devices_upload_stalled and the
//     connection closed, and the room it reserved is given back: the
//     send stays "uploading" and may be PUT again;
//   - GET /sends/{id}/content: the preview of an image (PNG, JPEG, GIF, WebP
//     only, inline, the headers of /nodes/{id}/content); 404 for any other
//     type; GET /sends/{id}/download: the file as an attachment, Range
//     supported; the send becomes "downloaded" and stays until it expires,
//     so that a cut download can be taken again;
//   - POST /sends/{id}/save {"folderId", "name"?}: {"node": {id, name,
//     parentId, spaceId}}, the file added to the folder as the caller, with
//     the rules of an upload (write on the folder, "name (2).ext", quota);
//     the pending copy is then deleted;
//   - POST /sends/{id}/decline (the target, 204) and DELETE /sends/{id}
//     (the sender, 204): the pending copy is deleted at once.
//
// A send that is not waiting any more answers 410 devices_send_gone. Every
// other refusal is {"error": {"code", "message"}} as in the core.
//
// # Pure functions
//
// Tested without database or HTTP; the handlers and the socket only wire
// them:
//   - MaySend(caller addon.UserID, from, to Device) error: both devices are
//     the caller's and not forgotten, and from is not to;
//   - Next(send Send, by Role, act Action, now time.Time) (State, error):
//     what a send may still do; Role is sender or target, Action one of
//     upload, download, save, decline, cancel, expire; a send past ExpireAfter
//     is "expired" whatever is asked, and only the target downloads, saves
//     or declines;
//   - Expired(send Send, now time.Time) bool.
//
// # Core extension points
//
// The pending copies live outside the person's files, in the storage of
// Orrby (local or S3), and count in their quota while they wait: Host.Blobs
// (internal/addon/blobs.go), key "send-<id>". Erasing the addon deletes
// them; deleting an account too.
//
// The WebSocket needs no new Host method: the core's chain of middleware
// lets a handler hijack the connection, and the handler lifts the server's
// read and write deadlines (http.ResponseController) as downloads do. Stop
// closes every socket, since http.Server.Shutdown does not wait for
// hijacked connections. The 24-hour expiry runs on Host.Every.
package devices

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"strings"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// ID is the Devices addon's id: its routes are under
// /api/v1/addons/devices/ and its tables are a_devices_*.
const ID = "devices"

// Limits of the contract (owner's decision, 2026-11-22, for the
// expiry; the others are the contract's own).
const (
	// MaxDevices is how many devices one account may keep.
	MaxDevices = 50
	// MaxConnections is how many sockets one account may hold at once.
	MaxConnections = 20
	// ExpireAfterHours is how long an unclaimed send waits before it is
	// deleted.
	ExpireAfterHours = 24
)

// expireEvery is how often the sends past their time are expired.
const expireEvery = time.Minute

//go:embed migrations/*.sql
var migrations embed.FS

// Addon is the Devices addon.
type Addon struct {
	mu   sync.Mutex
	host addon.Host
	hub  *hub

	// lmu guards locks and uploading.
	lmu sync.Mutex
	// locks serialize the actions on one send (save, download, decline,
	// cancel, expire), by send id, with the number of holders and waiters.
	locks map[string]*sendLock
	// uploading holds the sends whose bytes a PUT is receiving.
	uploading map[string]bool

	// stallAfter replaces StallAfter when set (the tests).
	stallAfter time.Duration
}

type sendLock struct {
	mu sync.Mutex
	n  int
}

// New returns a Devices addon, not started.
func New() *Addon { return &Addon{} }

var (
	_ addon.Addon  = (*Addon)(nil)
	_ addon.Router = (*Addon)(nil)
)

// Manifest describes the Devices addon.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_devices_name",
		DescriptionKey: "addon_devices_description",
		Version:        "0.1.0",
		Tables: []addon.Table{
			{Name: "a_devices_devices"},
			{Name: "a_devices_sends"},
		},
		Impact: impact,
	}
}

// impact counts what erasing takes away: the devices, and the files still
// waiting (their content goes with the addon's objects).
func impact(ctx context.Context, q addon.Querier) ([]addon.Count, error) {
	var devices, sends int64
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_devices_devices`).Scan(&devices); err != nil {
		return nil, err
	}
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_devices_sends
		WHERE state IN ('uploading', 'pending', 'downloaded')`).Scan(&sends); err != nil {
		return nil, err
	}
	return []addon.Count{
		{Key: "addon_devices_impact_devices", N: devices},
		{Key: "addon_devices_impact_sends", N: sends},
	}, nil
}

// Migrations returns the addon's goose files.
func (a *Addon) Migrations() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the embed pattern above guarantees the directory
	}
	return sub
}

// Start keeps the Host, pings the sockets every pingEvery and expires the
// sends past their time every minute.
func (a *Addon) Start(_ context.Context, h addon.Host) error {
	hb := newHub()
	a.mu.Lock()
	a.host, a.hub = h, hb
	a.mu.Unlock()
	h.Every("devices.ping", pingEvery, pingEvery, func(ctx context.Context) {
		hb.pingAll()
		checkSessions(ctx, h, hb)
	})
	h.Every("devices.expire", expireEvery, expireEvery, func(ctx context.Context) { a.expireDue(ctx, h, hb) })
	return nil
}

// Stop closes every socket: http.Server.Shutdown does not wait for
// hijacked connections.
func (a *Addon) Stop(context.Context) error {
	a.mu.Lock()
	hb := a.hub
	a.host, a.hub = nil, nil
	a.mu.Unlock()
	if hb != nil {
		hb.closeAll()
	}
	return nil
}

func (a *Addon) state() (addon.Host, *hub, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.host == nil {
		return nil, nil, addon.ErrStopped
	}
	return a.host, a.hub, nil
}

// lockSend holds the lock of the send id until the returned function.
func (a *Addon) lockSend(id string) (unlock func()) {
	a.lmu.Lock()
	if a.locks == nil {
		a.locks = map[string]*sendLock{}
	}
	l := a.locks[id]
	if l == nil {
		l = &sendLock{}
		a.locks[id] = l
	}
	l.n++
	a.lmu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		a.lmu.Lock()
		if l.n--; l.n == 0 {
			delete(a.locks, id)
		}
		a.lmu.Unlock()
	}
}

// claimUpload marks the send id as receiving its bytes; false when another
// PUT is receiving them.
func (a *Addon) claimUpload(id string) (done func(), ok bool) {
	a.lmu.Lock()
	defer a.lmu.Unlock()
	if a.uploading[id] {
		return nil, false
	}
	if a.uploading == nil {
		a.uploading = map[string]bool{}
	}
	a.uploading[id] = true
	return func() {
		a.lmu.Lock()
		delete(a.uploading, id)
		a.lmu.Unlock()
	}, true
}

// finishUpload makes an uploaded send pending and tells its target. A send
// cancelled or expired meanwhile loses the file it just received.
func (a *Addon) finishUpload(ctx context.Context, t *rt, s Send) error {
	defer a.lockSend(s.ID)()
	fresh, err := getSend(ctx, t.h.DB(), s.ID)
	if err != nil {
		return err
	}
	next, err := Next(fresh.Send, Sender, Upload, t.h.Now())
	moved := false
	if err == nil {
		moved, err = setState(ctx, t.h.DB(), s.ID, StateUploading, next, t.h.Now(), nil)
	}
	if err != nil || !moved {
		_ = t.h.Blobs().Delete(context.WithoutCancel(ctx), blobKey(s.ID))
		if err == nil {
			err = ErrGone
		}
		return err
	}
	row, err := getSend(ctx, t.h.DB(), s.ID)
	if err != nil {
		return err
	}
	t.hub.toDevices(map[string]any{"type": "send_pending", "send": sendOut(row)}, row.To)
	return nil
}

// finish ends a send (decline, cancel, expire), under its lock: its state
// first, then its file, then both ends are told.
func (a *Addon) finish(ctx context.Context, h addon.Host, hb *hub, s Send, by Role, act Action) error {
	next, err := Next(s, by, act, h.Now())
	if err != nil {
		return err
	}
	moved, err := setState(ctx, h.DB(), s.ID, s.State, next, h.Now(), nil)
	if err != nil {
		return err
	}
	if !moved {
		return ErrGone
	}
	if err := h.Blobs().Delete(context.WithoutCancel(ctx), blobKey(s.ID)); err != nil {
		h.Logger().Error("devices: delete the file of an ended send", "send", s.ID, "err", err)
	}
	a.updated(ctx, h, hb, s.ID)
	return nil
}

// updated tells both ends of the send id its new state.
func (a *Addon) updated(ctx context.Context, h addon.Host, hb *hub, id string) {
	row, err := getSend(ctx, h.DB(), id)
	if err != nil || row.ID == "" {
		return
	}
	hb.toDevices(map[string]any{"type": "send_updated", "send": sendOut(row)}, row.From, row.To)
}

// presence sends the whole list of owner's devices to their sockets.
func (a *Addon) presence(ctx context.Context, h addon.Host, hb *hub, owner addon.UserID) {
	list, err := listDevices(ctx, h.DB(), owner)
	if err != nil {
		h.Logger().Warn("devices: list for the presence", "err", err)
		return
	}
	now := h.Now()
	out := make([]deviceJSON, len(list))
	for i, d := range list {
		out[i] = a.deviceOut(d, hb, now)
	}
	hb.toOwner(owner, map[string]any{"type": "presence", "devices": out})
}

// serve runs the socket c once upgraded: it replaces the device's former
// socket, says hello, tells the other devices, and reads until it ends.
func (a *Addon) serve(h addon.Host, hb *hub, c *conn, release func()) {
	ctx := context.Background()
	old, ok := hb.add(c)
	release()
	if !ok {
		c.close()
		return
	}
	if old != nil {
		old.sendLast(map[string]string{"type": "replaced"})
	}
	_ = touchDevice(ctx, h.DB(), c.device, h.Now())
	d, err := getDevice(ctx, h.DB(), c.device)
	pending, perr := incoming(ctx, h.DB(), c.device)
	list, lerr := listDevices(ctx, h.DB(), c.owner)
	if err != nil || perr != nil || lerr != nil || d.ID == "" {
		hb.remove(c)
		c.close()
		return
	}
	now := h.Now()
	all := make([]deviceJSON, len(list))
	for i, x := range list {
		all[i] = a.deviceOut(x, hb, now)
	}
	c.send(map[string]any{"type": "hello", "device": a.deviceOut(d, hb, now), "devices": all, "pending": sendsOut(pending)})
	a.presence(ctx, h, hb, c.owner)
	h.Go("devices.socket", func(context.Context) {
		c.readLoop()
		if hb.remove(c) {
			_ = touchDevice(ctx, h.DB(), c.device, h.Now())
			a.presence(ctx, h, hb, c.owner)
		}
	})
}

// checkSessions closes the sockets whose session ended or whose account
// is disabled or deleted (security review of #252, 2026-11-23): a socket
// outlives the request that opened it, so it is checked again at every
// ping, each session once. A session that cannot be read now (a busy
// database) is left open until the next ping.
func checkSessions(ctx context.Context, h addon.Host, hb *hub) {
	type key struct {
		owner   addon.UserID
		session string
	}
	alive := map[key]bool{}
	for _, c := range hb.conns(func(*conn) bool { return true }) {
		k := key{c.owner, c.session}
		ok, seen := alive[k]
		if !seen {
			var err error
			ok, err = h.SessionAlive(ctx, c.owner, c.session)
			if err != nil {
				h.Logger().Warn("devices: check the session of a socket", "err", err)
				ok = true
			}
			alive[k] = ok
		}
		if !ok {
			c.close()
		}
	}
}

// expireDue expires the sends past their time: their files are deleted
// and both ends told. The sends over for a day more are then forgotten.
func (a *Addon) expireDue(ctx context.Context, h addon.Host, hb *hub) {
	now := h.Now()
	list, err := due(ctx, h.DB(), now)
	if err != nil {
		h.Logger().Error("devices: list the sends past their time", "err", err)
		return
	}
	for _, s := range list {
		unlock := a.lockSend(s.ID)
		fresh, err := getSend(ctx, h.DB(), s.ID)
		if err == nil && fresh.ID != "" {
			err = a.finish(ctx, h, hb, fresh.Send, Sender, Expire)
		}
		unlock()
		if err != nil && !errors.Is(err, ErrGone) {
			h.Logger().Error("devices: expire a send", "send", s.ID, "err", err)
		}
	}
	a.purge(ctx, h, now.Add(-ExpireAfter))
	a.reconcile(ctx, h)
}

// reconcile deletes the objects of the addon whose send is gone or over: a
// stop, or a failed delete, after a send was forgotten or ended. An object
// is listed only once its Put has ended (Blobs.Keys), and a send is
// written before its file, so a send being received is never taken for
// gone: its object is not listed yet, or its send is still uploading. A
// key that does not name a send is not the addon's and is left alone.
func (a *Addon) reconcile(ctx context.Context, h addon.Host) {
	keys, err := h.Blobs().Keys(ctx)
	if err != nil {
		h.Logger().Error("devices: list the files", "err", err)
		return
	}
	for _, key := range keys {
		id, ok := strings.CutPrefix(key, "send-")
		if !ok {
			continue
		}
		unlock := a.lockSend(id)
		s, err := getSend(ctx, h.DB(), id)
		if err == nil && !s.State.Waiting() {
			err = h.Blobs().Delete(ctx, key)
		}
		unlock()
		if err != nil {
			h.Logger().Error("devices: delete a file without a send", "key", key, "err", err)
		}
	}
}

// purge forgets the sends over whose time ended before before. Their
// files are deleted first (nothing happens when there is none): finish
// changes the state before it deletes the file, so a stop or a failed
// delete in between left a file that nothing else would see again once its
// send is forgotten (data review of #252, 2026-11-23). A send whose file
// cannot be deleted now is kept for the next run.
func (a *Addon) purge(ctx context.Context, h addon.Host, before time.Time) {
	ids, err := overBefore(ctx, h.DB(), before)
	if err != nil {
		h.Logger().Error("devices: list the sends that are over", "err", err)
		return
	}
	for _, id := range ids {
		if err := h.Blobs().Delete(ctx, blobKey(id)); err != nil {
			h.Logger().Error("devices: delete the file of a send that is over", "send", id, "err", err)
			return
		}
	}
	if err := purgeOver(ctx, h.DB(), before); err != nil {
		h.Logger().Error("devices: forget the sends that are over", "err", err)
	}
}
