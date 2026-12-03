package devices

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// The objects whose send is gone or over are deleted; the object of a send
// still uploading, and a key that names no send, are kept.
func TestReconcileDeletesObjectsWithoutASend(t *testing.T) {
	e := newEnv(t)
	laptop, phone := e.register("Laptop"), e.register("Phone")
	var up sendJSON
	if code := e.do("POST", "/sends", map[string]any{"from": laptop.ID, "to": phone.ID, "name": "up.txt", "size": 2}, &up); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	over := e.sendFile(laptop.ID, phone.ID, "over.txt", []byte("over"))
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_devices_sends SET state = 'cancelled' WHERE id = ?`, over.ID); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for key, data := range map[string]string{
		blobKey(up.ID):  "up", // its Put ended, finishUpload not yet
		blobKey("gone"): "ghost", "other": "not a send",
	} {
		if err := e.h.Blobs().Put(ctx, alex, key, bytes.NewReader([]byte(data)), int64(len(data))); err != nil {
			t.Fatal(err)
		}
	}
	e.a.expireDue(ctx, e.h, e.a.hub)
	keys := e.h.BlobKeys()
	slices.Sort(keys)
	if want := []string{"other", blobKey(up.ID)}; !slices.Equal(keys, want) {
		t.Errorf("objects after reconcile: %v, want %v", keys, want)
	}
}

// Forgetting a device deletes the device even when a file cannot be
// deleted now; the next run deletes the file.
func TestForgetDeviceFirstThenItsFiles(t *testing.T) {
	e := newEnv(t)
	laptop, phone := e.register("Laptop"), e.register("Phone")
	e.sendFile(laptop.ID, phone.ID, "a.txt", []byte("aaa"))
	e.h.BlobDeleteErr = errors.New("storage down")
	if code := e.do("DELETE", "/devices/"+phone.ID, nil, nil); code != http.StatusNoContent {
		t.Fatalf("forget with the storage down = %d, want 204", code)
	}
	var n int
	if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_devices_devices WHERE id = ?`, phone.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the device is still there (%d, %v)", n, err)
	}
	e.h.BlobDeleteErr = nil
	e.a.expireDue(t.Context(), e.h, e.a.hub)
	if keys := e.h.BlobKeys(); len(keys) != 0 {
		t.Errorf("objects after the next run: %v", keys)
	}
}

// A save interrupted after the file was made (before the send was marked
// saved) resumes: the retry marks it saved and answers with the file.
func TestInterruptedSaveResumes(t *testing.T) {
	e := newEnv(t)
	laptop, phone := e.register("Laptop"), e.register("Phone")
	s := e.sendFile(laptop.ID, phone.ID, "a.txt", []byte("aaa"))
	made, err := e.h.Blobs().SaveAs(t.Context(), alex, blobKey(s.ID), "dir", "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Node struct{ ID, Name string } `json:"node"`
	}
	if code := e.do("POST", "/sends/"+s.ID+"/save", map[string]any{"folderId": "dir"}, &out); code != http.StatusOK || out.Node.ID != made.ID {
		t.Fatalf("retry = %d %+v, want 200 with %s", code, out, made.ID)
	}
	var st string
	if err := e.db.QueryRowContext(t.Context(), `SELECT state FROM a_devices_sends WHERE id = ?`, s.ID).Scan(&st); err != nil || st != string(StateSaved) {
		t.Errorf("state = %q (%v), want saved", st, err)
	}
	if n := len(e.h.Saved()); n != 1 {
		t.Errorf("%d files saved, want 1", n)
	}
}

// A send whose state ended but whose file stayed (a stop or a failed delete
// between the two steps of finish) loses its file before it is forgotten.
func TestPurgeDeletesTheFileOfAnEndedSend(t *testing.T) {
	e := newEnv(t)
	laptop, phone := e.register("Laptop"), e.register("Phone")
	s := e.sendFile(laptop.ID, phone.ID, "left.txt", []byte("left"))
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_devices_sends SET state = 'declined' WHERE id = ?`, s.ID); err != nil {
		t.Fatal(err)
	}
	e.h.SetClock(t0.Add(3 * ExpireAfter))
	e.a.expireDue(t.Context(), e.h, e.a.hub)
	var n int
	if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_devices_sends`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if keys := e.h.BlobKeys(); len(keys) != 0 || n != 0 {
		t.Errorf("after the purge: objects %v, %d sends; want none", keys, n)
	}
}

// waitFor waits until cond holds, at most 5 s.
func waitFor(cond func() bool) bool {
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if cond() {
			return true
		}
	}
	return cond()
}

// putHeldOpen starts the PUT of the send id announcing size bytes, whose
// body only comes from the returned writer, and waits until the addon
// receives it. Its status comes on the channel once it ends (0 when the
// request failed: the connection cut).
func (e *env) putHeldOpen(id string, size int64) (*io.PipeWriter, <-chan int) {
	e.t.Helper()
	pr, pw := io.Pipe()
	done := make(chan int, 1)
	go func() {
		req, err := http.NewRequestWithContext(e.t.Context(), http.MethodPut, e.srv.URL+"/sends/"+id+"/content", pr)
		if err != nil {
			done <- 0
			return
		}
		req.ContentLength = size
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- 0
			return
		}
		_ = res.Body.Close()
		done <- res.StatusCode
	}()
	if !waitFor(func() bool {
		e.a.lmu.Lock()
		defer e.a.lmu.Unlock()
		return e.a.uploading[id]
	}) {
		e.t.Fatal("the PUT never reached the addon")
	}
	return pw, done
}

// A device forgotten while a PUT of its send is still open: no file
// survives, and nothing is left for the forgotten device. The device goes
// first: when the file of its send is deleted, the send is gone already,
// so a PUT that ends right then finds nothing to make pending. The other
// order (files, then device) lets a PUT end in between and keep a file
// for a send that the device's delete then takes away (counter
// verification of #252, 2026-11-23).
func TestForgetWithAPutHeldOpen(t *testing.T) {
	e := newEnv(t)
	laptop, phone := e.register("Laptop"), e.register("Phone")
	content := []byte("0123456789")
	var s sendJSON
	if code := e.do("POST", "/sends", map[string]any{"from": laptop.ID, "to": phone.ID, "name": "a.txt", "size": len(content)}, &s); code != http.StatusCreated {
		t.Fatalf("create send = %d", code)
	}
	pw, done := e.putHeldOpen(s.ID, int64(len(content)))
	if _, err := pw.Write(content[:4]); err != nil {
		t.Fatal(err)
	}

	var seen, early atomic.Int32
	e.h.OnBlobDelete(func(key string) {
		if key != blobKey(s.ID) {
			return
		}
		seen.Add(1)
		var n int
		if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_devices_sends WHERE id = ?`, s.ID).Scan(&n); err != nil || n != 0 {
			early.Add(1)
		}
	})
	if code := e.do("DELETE", "/devices/"+phone.ID, nil, nil); code != http.StatusNoContent {
		t.Fatalf("forget = %d, want 204", code)
	}
	if seen.Load() == 0 {
		t.Fatal("the forget deleted no file of the device's send")
	}
	if early.Load() != 0 {
		t.Error("the file of the send was deleted while the send was still there: a PUT ending then keeps a file")
	}

	if _, err := pw.Write(content[4:]); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	select {
	case code := <-done:
		if code == http.StatusOK {
			t.Error("the PUT of a forgotten device's send was accepted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the PUT never ended")
	}
	if keys := e.h.BlobKeys(); len(keys) != 0 {
		t.Errorf("files kept after the forget: %v", keys)
	}
	var n int
	if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM a_devices_sends WHERE from_id = ? OR to_id = ?`, phone.ID, phone.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("sends of the forgotten device: %d (%v)", n, err)
	}
}
