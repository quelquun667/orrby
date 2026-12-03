package devices

import (
	"bufio"
	"crypto/sha1" //nolint:gosec // RFC 6455 names SHA-1 for Sec-WebSocket-Accept; no security rests on it
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// A small WebSocket server (RFC 6455), enough for the messages of the
// contract: the server sends JSON text frames and pings; the browser sends
// nothing but pongs and the close. Orrby takes no dependency for it.

const (
	// pingEvery is how often every socket is pinged.
	pingEvery = 10 * time.Second
	// silentAfter closes a socket that sent nothing (no pong) for so long:
	// a closed tab whose connection was not closed ends its presence then.
	silentAfter = 25 * time.Second
	// writeWait bounds one write to a socket.
	writeWait = 10 * time.Second
	// maxFrame is the largest frame a browser may send: it sends only
	// pongs and the close.
	maxFrame = 4 << 10
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// Opcodes.
const (
	opText  = 0x1
	opClose = 0x8
	opPing  = 0x9
	opPong  = 0xA
)

var errBadFrame = errors.New("devices: bad websocket frame")

// headerHas reports whether the comma-separated header h holds token.
func headerHas(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// isUpgrade reports whether r asks for a WebSocket of version 13.
func isUpgrade(r *http.Request) bool {
	key, err := base64.StdEncoding.DecodeString(r.Header.Get("Sec-WebSocket-Key"))
	return r.Method == http.MethodGet && headerHas(r.Header, "Connection", "upgrade") &&
		headerHas(r.Header, "Upgrade", "websocket") && r.Header.Get("Sec-WebSocket-Version") == "13" &&
		err == nil && len(key) == 16
}

func acceptKey(key string) string {
	h := sha1.New() //nolint:gosec // see the import
	h.Write([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// upgrade hijacks the connection of r and answers 101.
func upgrade(w http.ResponseWriter, r *http.Request) (net.Conn, *bufio.Reader, error) {
	nc, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, nil, err
	}
	// The server's deadlines of the request end here: the socket keeps its own.
	_ = nc.SetDeadline(time.Time{})
	_ = nc.SetWriteDeadline(time.Now().Add(writeWait))
	_, err = io.WriteString(nc, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Accept: "+acceptKey(r.Header.Get("Sec-WebSocket-Key"))+"\r\n\r\n")
	if err != nil {
		_ = nc.Close()
		return nil, nil, err
	}
	return nc, rw.Reader, nil
}

// frame encodes one unmasked, final frame (a server's).
func frame(op byte, payload []byte) []byte {
	b := make([]byte, 0, len(payload)+10)
	b = append(b, 0x80|op)
	switch n := len(payload); {
	case n < 126:
		b = append(b, byte(n))
	case n <= 0xffff:
		b = append(b, 126)
		b = binary.BigEndian.AppendUint16(b, uint16(n))
	default:
		b = append(b, 127)
		b = binary.BigEndian.AppendUint64(b, uint64(n))
	}
	return append(b, payload...)
}

// readFrame reads one frame of a client: masked, at most maxFrame bytes.
func readFrame(br *bufio.Reader) (op byte, payload []byte, err error) {
	var h [2]byte
	if _, err := io.ReadFull(br, h[:]); err != nil {
		return 0, nil, err
	}
	op = h[0] & 0x0f
	if h[1]&0x80 == 0 {
		return 0, nil, errBadFrame // a client's frames are masked
	}
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		n = binary.BigEndian.Uint64(ext[:])
	}
	if n > maxFrame || (op >= 0x8 && n > 125) {
		return 0, nil, errBadFrame
	}
	var mask [4]byte
	if _, err := io.ReadFull(br, mask[:]); err != nil {
		return 0, nil, err
	}
	payload = make([]byte, n)
	if _, err := io.ReadFull(br, payload); err != nil {
		return 0, nil, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return op, payload, nil
}

// conn is the open socket of one device. Frames go out through a queue
// read by the socket's own writer (writeLoop): a sender never waits for a
// peer that does not read. A queue that fills (maxQueued bytes, or
// queueFrames frames) closes the socket: a browser that reads its socket
// never comes near it, and the memory of one socket stays bounded
// (security review of #252, 2026-11-23).
type conn struct {
	device string
	owner  addon.UserID
	// session is the id of the session that opened the socket, checked
	// again at every ping.
	session string
	nc      net.Conn
	br      *bufio.Reader

	qmu     sync.Mutex
	queue   chan outFrame
	queued  int  // bytes in queue, under qmu
	closing bool // a last frame is queued, under qmu
	done    chan struct{}
	closed  atomic.Bool
}

// outFrame is one encoded frame; last closes the socket once written.
type outFrame struct {
	b    []byte
	last bool
}

const (
	// queueFrames and maxQueued bound what waits for one socket: at most
	// MaxConnections times maxQueued bytes per account.
	queueFrames = 64
	maxQueued   = 64 << 10
)

// newConn makes the socket of device, and starts its writer.
func newConn(device string, owner addon.UserID, session string, nc net.Conn, br *bufio.Reader) *conn {
	c := &conn{device: device, owner: owner, session: session, nc: nc, br: br,
		queue: make(chan outFrame, queueFrames), done: make(chan struct{})}
	go c.writeLoop()
	return c
}

// write queues one frame, without waiting: false when the socket is
// closed, or closed now because its queue is full.
func (c *conn) write(op byte, payload []byte) bool {
	return c.enqueue(outFrame{b: frame(op, payload)})
}

func (c *conn) enqueue(f outFrame) bool {
	c.qmu.Lock()
	defer c.qmu.Unlock()
	if c.closed.Load() || c.closing {
		return false
	}
	if c.queued+len(f.b) > maxQueued {
		c.close()
		return false
	}
	select {
	case c.queue <- f:
		c.queued += len(f.b)
		c.closing = f.last
		return true
	default:
		c.close()
		return false
	}
}

// writeLoop writes the queued frames, each within writeWait, until the
// socket closes; a write that fails, or a last frame, closes it.
func (c *conn) writeLoop() {
	for {
		select {
		case <-c.done:
			return
		case f := <-c.queue:
			c.qmu.Lock()
			c.queued -= len(f.b)
			c.qmu.Unlock()
			_ = c.nc.SetWriteDeadline(time.Now().Add(writeWait))
			if _, err := c.nc.Write(f.b); err != nil || f.last {
				c.close()
				return
			}
		}
	}
}

// send queues one message as a JSON text frame.
func (c *conn) send(v any) {
	b, err := json.Marshal(v)
	if err == nil {
		_ = c.write(opText, b)
	}
}

// sendLast queues one message, then closes the socket once it is written
// (at once when the queue is full).
func (c *conn) sendLast(v any) {
	b, err := json.Marshal(v)
	if err != nil || !c.enqueue(outFrame{b: frame(opText, b), last: true}) {
		c.close()
	}
}

func (c *conn) close() {
	if c.closed.CompareAndSwap(false, true) {
		close(c.done)
		_ = c.nc.Close()
	}
}

// waitClosed waits until the socket is closed, at most writeWait.
func (c *conn) waitClosed() {
	t := time.NewTimer(writeWait)
	defer t.Stop()
	select {
	case <-c.done:
	case <-t.C:
	}
}

// readLoop reads the browser's frames until the socket ends: a close, an
// error, a bad frame, or silentAfter without any frame.
func (c *conn) readLoop() {
	defer c.close()
	for {
		_ = c.nc.SetReadDeadline(time.Now().Add(silentAfter))
		op, payload, err := readFrame(c.br)
		if err != nil {
			return
		}
		switch op {
		case opClose:
			// The writer answers, after what is queued, then closes.
			if c.enqueue(outFrame{b: frame(opClose, payload[:min(len(payload), 2)]), last: true}) {
				c.waitClosed()
			}
			return
		case opPing:
			_ = c.write(opPong, payload)
		}
	}
}

// hub holds the open sockets, one per device.
type hub struct {
	mu       sync.Mutex
	byDevice map[string]*conn
	// reserved counts, per account, the sockets being opened (checked
	// against MaxConnections before the upgrade).
	reserved map[addon.UserID]int
	stopped  bool
}

func newHub() *hub {
	return &hub{byDevice: map[string]*conn{}, reserved: map[addon.UserID]int{}}
}

// openLocked counts owner's sockets, open or being opened.
func (h *hub) openLocked(owner addon.UserID) int {
	n := h.reserved[owner]
	for _, c := range h.byDevice {
		if c.owner == owner {
			n++
		}
	}
	return n
}

// reserve takes a place for a socket of device before the upgrade:
// false past MaxConnections (a device replacing its own socket always
// may). release gives it back if the upgrade fails.
func (h *hub) reserve(owner addon.UserID, device string) (release func(), ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, replacing := h.byDevice[device]
	if h.stopped || !MayConnect(h.openLocked(owner), replacing) {
		return nil, false
	}
	h.reserved[owner]++
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.reserved[owner]--; h.reserved[owner] <= 0 {
				delete(h.reserved, owner)
			}
		})
	}, true
}

// add makes c its device's socket and returns the one it replaces.
func (h *hub) add(c *conn) (old *conn, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return nil, false
	}
	old = h.byDevice[c.device]
	h.byDevice[c.device] = c
	return old, true
}

// remove forgets c, and reports whether it was its device's socket.
func (h *hub) remove(c *conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.byDevice[c.device] != c {
		return false
	}
	delete(h.byDevice, c.device)
	return true
}

// drop closes the socket of device, if any, without a message.
func (h *hub) drop(device string) {
	h.mu.Lock()
	c := h.byDevice[device]
	delete(h.byDevice, device)
	h.mu.Unlock()
	if c != nil {
		c.close()
	}
}

func (h *hub) online(device string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.byDevice[device]
	return ok
}

func (h *hub) conns(match func(*conn) bool) []*conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*conn
	for _, c := range h.byDevice {
		if match(c) {
			out = append(out, c)
		}
	}
	return out
}

// toDevices sends v to the sockets of the devices named.
func (h *hub) toDevices(v any, devices ...string) {
	for _, c := range h.conns(func(c *conn) bool {
		for _, d := range devices {
			if c.device == d {
				return true
			}
		}
		return false
	}) {
		c.send(v)
	}
}

// toOwner sends v to every socket of owner.
func (h *hub) toOwner(owner addon.UserID, v any) {
	for _, c := range h.conns(func(c *conn) bool { return c.owner == owner }) {
		c.send(v)
	}
}

// pingAll pings every socket without waiting for any (the pings are
// queued); one that does not answer is closed by its read loop after
// silentAfter.
func (h *hub) pingAll() {
	for _, c := range h.conns(func(*conn) bool { return true }) {
		_ = c.write(opPing, nil)
	}
}

// closeAll closes every socket and refuses new ones (Stop).
func (h *hub) closeAll() {
	h.mu.Lock()
	h.stopped = true
	all := h.byDevice
	h.byDevice = map[string]*conn{}
	h.mu.Unlock()
	for _, c := range all {
		c.close()
	}
}
