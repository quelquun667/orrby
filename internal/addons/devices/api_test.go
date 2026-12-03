package devices

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

const (
	alex    addon.UserID = 1
	camille addon.UserID = 2
)

var dbSeq atomic.Int64

// env is a started Devices addon on a fake Host, served by a real HTTP
// server (the sockets need one).
type env struct {
	t   *testing.T
	a   *Addon
	h   *addontest.Host
	db  *sql.DB
	srv *httptest.Server
	// logs is what the addon logged through the Host.
	logs *syncBuffer
}

// syncBuffer is a bytes.Buffer the addon's goroutines and the test may use
// at the same time.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvDSN(t, "file:devices"+strconv.FormatInt(dbSeq.Add(1), 10)+
		"?mode=memory&cache=shared&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
}

// newFileEnv is newEnv on a database file opened as orrby.db is
// (internal/db.Open: BEGIN IMMEDIATE, WAL, busy_timeout).
func newFileEnv(t *testing.T) *env {
	t.Helper()
	return newEnvDSN(t, "file:"+filepath.Join(t.TempDir(), "orrby.db")+"?_txlock=immediate"+
		"&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
}

func newEnvDSN(t *testing.T, dsn string) *env {
	t.Helper()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL);
		INSERT INTO users (username) VALUES ('alex'), ('camille')`); err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	h := &addontest.Host{
		AddonID: ID, Database: db, CallerID: alex, Log: logs,
		Accounts: map[addon.UserID]addon.Account{alex: {ID: alex, Username: "alex"}, camille: {ID: camille, Username: "camille"}},
		Files: map[string]addon.Node{
			"photo":  {ID: "photo", SpaceID: 1, Name: "photo.png", Size: 4, MIME: "image/png"},
			"dir":    {ID: "dir", SpaceID: 1, Name: "Photos", IsDir: true},
			"secret": {ID: "secret", SpaceID: 2, Name: "secret.txt", Size: 6},
		},
		Content: map[string][]byte{"photo": []byte("\x89PNG"), "secret": []byte("secret")},
		Levels: map[addon.UserID]map[string]access.Level{
			alex: {"photo": access.Write, "dir": access.Write},
		},
		Clock: t0,
	}
	a := New()
	if err := a.Start(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(func() { _ = a.Stop(t.Context()); srv.Close() })
	return &env{t: t, a: a, h: h, db: db, srv: srv, logs: logs}
}

// do sends a request and decodes a JSON answer into out (when not nil).
func (e *env) do(method, path string, body any, out any) int {
	e.t.Helper()
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		r = bytes.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		r = bytes.NewReader(j)
	}
	req, _ := http.NewRequestWithContext(e.t.Context(), method, e.srv.URL+path, r)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("%s %s: %d %s: %v", method, path, res.StatusCode, raw, err)
		}
	}
	return res.StatusCode
}

// get sends a plain GET.
func (e *env) get(path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodGet, e.srv.URL+path, nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(req)
}

func (e *env) register(name string) deviceJSON {
	e.t.Helper()
	var d deviceJSON
	if code := e.do("POST", "/devices", map[string]any{"name": name}, &d); code != http.StatusCreated {
		e.t.Fatalf("register %s = %d", name, code)
	}
	return d
}

// sendFile sends content from a device's file and returns the send.
func (e *env) sendFile(from, to, name string, content []byte) sendJSON {
	e.t.Helper()
	var s sendJSON
	if code := e.do("POST", "/sends", map[string]any{"from": from, "to": to, "name": name, "size": len(content), "mime": "text/plain"}, &s); code != http.StatusCreated {
		e.t.Fatalf("create send = %d", code)
	}
	if code := e.do("PUT", "/sends/"+s.ID+"/content", content, &s); code != http.StatusOK {
		e.t.Fatalf("upload = %d", code)
	}
	return s
}

// wsClient is a browser's socket, enough for the tests.
type wsClient struct {
	t  *testing.T
	c  net.Conn
	br *bufio.Reader
}

// dial opens the socket of device with origin; the status answered, and
// the client when it is 101.
func (e *env) dial(device, origin string) (*wsClient, int) {
	e.t.Helper()
	host := strings.TrimPrefix(e.srv.URL, "http://")
	c, err := (&net.Dialer{}).DialContext(e.t.Context(), "tcp", host)
	if err != nil {
		e.t.Fatal(err)
	}
	key := make([]byte, 16)
	_, _ = rand.Read(key)
	req := "GET /ws?device=" + device + " HTTP/1.1\r\nHost: " + host + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: " + base64.StdEncoding.EncodeToString(key) + "\r\n"
	if origin != "" {
		req += "Origin: " + origin + "\r\n"
	}
	if _, err := io.WriteString(c, req+"\r\n"); err != nil {
		e.t.Fatal(err)
	}
	br := bufio.NewReader(c)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	res, err := http.ReadResponse(br, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusSwitchingProtocols {
		_ = c.Close()
		return nil, res.StatusCode
	}
	w := &wsClient{t: e.t, c: c, br: br}
	e.t.Cleanup(func() { _ = c.Close() })
	return w, res.StatusCode
}

func (e *env) origin() string { return e.srv.URL }

// write sends one masked frame.
func (w *wsClient) write(op byte, payload []byte) {
	b := []byte{0x80 | op, 0x80 | byte(len(payload)&0x7f)}
	mask := []byte{1, 2, 3, 4}
	b = append(b, mask...)
	for i, p := range payload {
		b = append(b, p^mask[i%4])
	}
	_, _ = w.c.Write(b)
}

// next returns the next message, answering pings; nil when the socket ends.
func (w *wsClient) next() map[string]any {
	w.t.Helper()
	_ = w.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var h [2]byte
		if _, err := io.ReadFull(w.br, h[:]); err != nil {
			return nil
		}
		n := uint64(h[1] & 0x7f)
		switch n {
		case 126:
			var x [2]byte
			_, _ = io.ReadFull(w.br, x[:])
			n = uint64(binary.BigEndian.Uint16(x[:]))
		case 127:
			var x [8]byte
			_, _ = io.ReadFull(w.br, x[:])
			n = binary.BigEndian.Uint64(x[:])
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(w.br, p); err != nil {
			return nil
		}
		switch h[0] & 0x0f {
		case opPing:
			w.write(opPong, p)
		case opClose:
			return nil
		case opText:
			var m map[string]any
			if err := json.Unmarshal(p, &m); err != nil {
				w.t.Fatal(err)
			}
			return m
		}
	}
}

// until returns the first message of type typ.
func (w *wsClient) until(typ string) map[string]any {
	w.t.Helper()
	for {
		m := w.next()
		if m == nil {
			w.t.Fatalf("socket ended before a %q message", typ)
		}
		if m["type"] == typ {
			return m
		}
	}
}

func TestRegisterRenameForget(t *testing.T) {
	e := newEnv(t)
	d := e.register("Firefox on Windows")
	var again deviceJSON
	if code := e.do("POST", "/devices", map[string]any{"id": d.ID, "name": "other"}, &again); code != http.StatusOK || again.ID != d.ID || again.Name != "Firefox on Windows" {
		t.Errorf("register again = %d %+v, want 200 and the same device", code, again)
	}
	if code := e.do("POST", "/devices", map[string]any{"name": " "}, nil); code != http.StatusUnprocessableEntity {
		t.Errorf("empty name = %d, want 422", code)
	}
	var renamed deviceJSON
	if code := e.do("PATCH", "/devices/"+d.ID, map[string]any{"name": "Laptop"}, &renamed); code != http.StatusOK || renamed.Name != "Laptop" {
		t.Errorf("rename = %d %+v", code, renamed)
	}
	// Camille sees nothing of Alex's device, and may not rename it.
	e.h.CallerID = camille
	var list struct{ Devices []deviceJSON }
	if e.do("GET", "/devices", nil, &list); len(list.Devices) != 0 {
		t.Errorf("Camille lists %d devices", len(list.Devices))
	}
	if code := e.do("PATCH", "/devices/"+d.ID, map[string]any{"name": "x"}, nil); code != http.StatusNotFound {
		t.Errorf("Camille renames Alex's device = %d, want 404", code)
	}
	if code := e.do("DELETE", "/devices/"+d.ID, nil, nil); code != http.StatusNotFound {
		t.Errorf("Camille forgets Alex's device = %d, want 404", code)
	}
	// Alex's id given by Camille registers a new device of hers.
	var hers deviceJSON
	if code := e.do("POST", "/devices", map[string]any{"id": d.ID, "name": "Pixel"}, &hers); code != http.StatusCreated || hers.ID == d.ID {
		t.Errorf("Camille with Alex's id = %d %+v, want a new device", code, hers)
	}
	e.h.CallerID = alex
	for i := 1; i < MaxDevices; i++ {
		e.register(fmt.Sprintf("device %d", i))
	}
	var fail struct{ Error errorDetail }
	if code := e.do("POST", "/devices", map[string]any{"name": "one more"}, &fail); code != http.StatusConflict || fail.Error.Code != "devices_too_many" {
		t.Errorf("51st device = %d %v, want 409 devices_too_many", code, fail.Error.Code)
	}
	if code := e.do("DELETE", "/devices/"+d.ID, nil, nil); code != http.StatusNoContent {
		t.Errorf("forget = %d", code)
	}
	if e.do("GET", "/devices", nil, &list); len(list.Devices) != MaxDevices-1 {
		t.Errorf("%d devices after forgetting one", len(list.Devices))
	}
}

func TestSocketGuards(t *testing.T) {
	e := newEnv(t)
	d := e.register("Laptop")
	if _, code := e.dial(d.ID, ""); code != http.StatusForbidden {
		t.Errorf("no Origin = %d, want 403", code)
	}
	if _, code := e.dial(d.ID, "https://evil.example"); code != http.StatusForbidden {
		t.Errorf("another site's Origin = %d, want 403", code)
	}
	if _, code := e.dial("missing", e.origin()); code != http.StatusNotFound {
		t.Errorf("unknown device = %d, want 404", code)
	}
	e.h.CallerID = camille
	if _, code := e.dial(d.ID, e.origin()); code != http.StatusNotFound {
		t.Errorf("Camille opens Alex's device = %d, want 404", code)
	}
	e.h.CallerID = alex
	res, err := e.get("/ws?device=" + d.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusForbidden && res.StatusCode != http.StatusBadRequest {
		t.Errorf("a plain GET = %d, want 400 or 403", res.StatusCode)
	}
}

func TestSocketLimitAndReplace(t *testing.T) {
	e := newEnv(t)
	var socks []*wsClient
	var ids []string
	for i := 0; i <= MaxConnections; i++ {
		ids = append(ids, e.register(fmt.Sprintf("tab %d", i)).ID)
	}
	for i := 0; i < MaxConnections; i++ {
		w, code := e.dial(ids[i], e.origin())
		if code != http.StatusSwitchingProtocols {
			t.Fatalf("socket %d = %d", i, code)
		}
		w.until("hello")
		socks = append(socks, w)
	}
	if _, code := e.dial(ids[MaxConnections], e.origin()); code != http.StatusTooManyRequests {
		t.Errorf("21st socket = %d, want 429", code)
	}
	// A device replacing its own socket always may; the old one is told.
	w, code := e.dial(ids[0], e.origin())
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("replace = %d", code)
	}
	w.until("hello")
	socks[0].until("replaced")
	if socks[0].next() != nil {
		t.Error("the replaced socket stays open")
	}
	// A closed tab ends its presence: another tab hears it at once.
	socks[1].write(opClose, []byte{0x03, 0xe8})
	for {
		m := w.until("presence")
		online := 0
		for _, d := range m["devices"].([]any) {
			if d.(map[string]any)["online"] == true {
				online++
			}
		}
		if online == MaxConnections-1 {
			break
		}
	}
}

func TestSendSaveAndOffline(t *testing.T) {
	e := newEnv(t)
	laptop, phone := e.register("Laptop"), e.register("Phone")
	lw, _ := e.dial(laptop.ID, e.origin())
	hello := lw.until("hello")
	if hello["device"].(map[string]any)["id"] != laptop.ID {
		t.Fatalf("hello = %v", hello)
	}
	// The phone is offline: the send waits for it.
	content := []byte("hello from the laptop")
	s := e.sendFile(laptop.ID, phone.ID, "note.txt", content)
	if s.State != StatePending || e.h.BlobBytes(alex) != int64(len(content)) {
		t.Fatalf("send = %+v, objects %d bytes", s, e.h.BlobBytes(alex))
	}
	pw, _ := e.dial(phone.ID, e.origin())
	ph := pw.until("hello")
	pending := ph["pending"].([]any)
	if len(pending) != 1 || pending[0].(map[string]any)["id"] != s.ID {
		t.Fatalf("hello of the phone back online: %v", ph)
	}
	var sends struct{ Incoming, Outgoing []sendJSON }
	if e.do("GET", "/sends?device="+phone.ID, nil, &sends); len(sends.Incoming) != 1 || len(sends.Outgoing) != 0 {
		t.Errorf("sends of the phone = %+v", sends)
	}
	// Now online, the phone hears a new send at once.
	s2 := e.sendFile(laptop.ID, phone.ID, "b.txt", []byte("second"))
	if got := pw.until("send_pending")["send"].(map[string]any)["id"]; got != s2.ID {
		t.Errorf("send_pending for %v, want %s", got, s2.ID)
	}
	// Download, then save: the laptop hears both.
	res, err := e.get("/sends/" + s.ID + "/download")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if !bytes.Equal(got, content) || !strings.Contains(res.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("download = %q, %s", got, res.Header.Get("Content-Disposition"))
	}
	if st := lw.until("send_updated")["send"].(map[string]any)["state"]; st != string(StateDownloaded) {
		t.Errorf("after the download the laptop hears %v", st)
	}
	var saved struct{ Node savedJSON }
	if code := e.do("POST", "/sends/"+s.ID+"/save", map[string]any{"folderId": "dir"}, &saved); code != http.StatusOK {
		t.Fatalf("save = %d", code)
	}
	file := e.h.Saved()[saved.Node.ID]
	if !bytes.Equal(file.Content, content) || file.Node.ParentID != "dir" || file.Node.Name != "note.txt" {
		t.Errorf("saved %+v", file.Node)
	}
	if st := lw.until("send_updated")["send"].(map[string]any)["state"]; st != string(StateSaved) {
		t.Errorf("after the save the laptop hears %v", st)
	}
	if code := e.do("POST", "/sends/"+s.ID+"/save", map[string]any{"folderId": "dir"}, nil); code != http.StatusGone {
		t.Errorf("save twice = %d, want 410", code)
	}
	if code := e.do("POST", "/sends/"+s2.ID+"/save", map[string]any{"folderId": "secret-folder"}, nil); code != http.StatusNotFound {
		t.Errorf("save into an unknown folder = %d, want 404", code)
	}
}

func TestSendRules(t *testing.T) {
	e := newEnv(t)
	laptop, phone := e.register("Laptop"), e.register("Phone")
	e.h.CallerID = camille
	hers := e.register("Pixel")
	e.h.CallerID = alex
	for _, to := range []string{hers.ID, "missing"} {
		if code := e.do("POST", "/sends", map[string]any{"from": laptop.ID, "to": to, "nodeId": "photo"}, nil); code != http.StatusNotFound {
			t.Errorf("send to %s = %d, want 404", to, code)
		}
	}
	if code := e.do("POST", "/sends", map[string]any{"from": laptop.ID, "to": laptop.ID, "nodeId": "photo"}, nil); code != http.StatusUnprocessableEntity {
		t.Errorf("send to itself = %d, want 422", code)
	}
	if code := e.do("POST", "/sends", map[string]any{"from": laptop.ID, "to": phone.ID, "nodeId": "secret"}, nil); code != http.StatusNotFound {
		t.Errorf("send a file Alex may not read = %d, want 404", code)
	}
	var s sendJSON
	if code := e.do("POST", "/sends", map[string]any{"from": laptop.ID, "to": phone.ID, "nodeId": "photo"}, &s); code != http.StatusCreated || s.State != StatePending || !s.HasPreview {
		t.Fatalf("send a file of Orrby = %d %+v", code, s)
	}
	// Camille may not touch Alex's send.
	e.h.CallerID = camille
	for _, r := range [][2]string{{"GET", "/download"}, {"GET", "/content"}, {"POST", "/decline"}, {"DELETE", ""}} {
		if code := e.do(r[0], "/sends/"+s.ID+r[1], nil, nil); code != http.StatusNotFound {
			t.Errorf("Camille %s %s = %d, want 404", r[0], r[1], code)
		}
	}
	e.h.CallerID = alex
	// The size announced is the size received.
	var up sendJSON
	e.do("POST", "/sends", map[string]any{"from": phone.ID, "to": laptop.ID, "name": "a.bin", "size": 10}, &up)
	if code := e.do("PUT", "/sends/"+up.ID+"/content", []byte("short"), nil); code != http.StatusBadRequest {
		t.Errorf("short upload = %d, want 400", code)
	}
	if code := e.do("POST", "/sends/"+up.ID+"/decline", nil, nil); code != http.StatusNotFound {
		t.Errorf("decline a send still uploading = %d, want 404", code)
	}
	// Decline deletes the file at once.
	if code := e.do("POST", "/sends/"+s.ID+"/decline", nil, nil); code != http.StatusNoContent {
		t.Errorf("decline = %d", code)
	}
	if code := e.do("GET", "/sends/"+s.ID+"/download", nil, nil); code != http.StatusGone {
		t.Errorf("download a declined send = %d, want 410", code)
	}
	if e.h.BlobBytes(alex) != 0 {
		t.Errorf("objects left after the decline: %v", e.h.BlobKeys())
	}
	// The quota: a send that does not fit is refused at once.
	e.h.BlobQuota = map[addon.UserID]int64{alex: 5}
	var fail struct{ Error errorDetail }
	if code := e.do("POST", "/sends", map[string]any{"from": laptop.ID, "to": phone.ID, "name": "big", "size": 6}, &fail); code != http.StatusRequestEntityTooLarge || fail.Error.Code != "quota_exceeded" {
		t.Errorf("past the quota = %d %s, want 413 quota_exceeded", code, fail.Error.Code)
	}
}

func TestExpiryAndForget(t *testing.T) {
	e := newEnv(t)
	laptop, phone, tablet := e.register("Laptop"), e.register("Phone"), e.register("Tablet")
	old := e.sendFile(laptop.ID, phone.ID, "old.txt", []byte("old"))
	lw, _ := e.dial(laptop.ID, e.origin())
	lw.until("hello")
	e.h.SetClock(t0.Add(ExpireAfter - time.Second))
	fresh := e.sendFile(laptop.ID, phone.ID, "fresh.txt", []byte("fresh"))
	e.a.expireDue(t.Context(), e.h, e.a.hub)
	var s sendsOutJSON
	if e.do("GET", "/sends?device="+phone.ID, nil, &s); len(s.Incoming) != 2 {
		t.Fatalf("before 24 h: %d waiting, want 2", len(s.Incoming))
	}
	e.h.SetClock(t0.Add(ExpireAfter))
	e.a.expireDue(t.Context(), e.h, e.a.hub)
	if st := lw.until("send_updated")["send"].(map[string]any); st["id"] != old.ID || st["state"] != string(StateExpired) {
		t.Errorf("the laptop hears %v, want %s expired", st, old.ID)
	}
	if e.do("GET", "/sends?device="+phone.ID, nil, &s); len(s.Incoming) != 1 || s.Incoming[0].ID != fresh.ID {
		t.Errorf("after 24 h: %+v, want only the fresh send", s.Incoming)
	}
	if keys := e.h.BlobKeys(); len(keys) != 1 || keys[0] != blobKey(fresh.ID) {
		t.Errorf("objects after the expiry: %v", keys)
	}
	if code := e.do("POST", "/sends/"+old.ID+"/save", map[string]any{"folderId": "dir"}, nil); code != http.StatusGone {
		t.Errorf("save an expired send = %d, want 410", code)
	}
	// A day later, the expired send is forgotten.
	e.h.SetClock(t0.Add(3 * ExpireAfter))
	e.a.expireDue(t.Context(), e.h, e.a.hub)
	if code := e.do("POST", "/sends/"+old.ID+"/save", map[string]any{"folderId": "dir"}, nil); code != http.StatusNotFound {
		t.Errorf("a forgotten send = %d, want 404", code)
	}
	// Forgetting a device deletes the files of its sends.
	e.h.SetClock(t0.Add(4 * ExpireAfter))
	e.sendFile(tablet.ID, phone.ID, "t.txt", []byte("tab"))
	if code := e.do("DELETE", "/devices/"+phone.ID, nil, nil); code != http.StatusNoContent {
		t.Fatalf("forget = %d", code)
	}
	if keys := e.h.BlobKeys(); len(keys) != 0 {
		t.Errorf("objects left after forgetting the phone: %v", keys)
	}
}

type sendsOutJSON struct{ Incoming, Outgoing []sendJSON }

func TestManifestIsValid(t *testing.T) {
	t.Parallel()
	a := New()
	if err := addon.Validate(a.Manifest(), a.Migrations()); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}
