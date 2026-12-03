package webdav

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// The drive does nothing on files by itself: each operation is a call of
// the core's own API (Host.APIFor), with the person's token as a bearer. The
// API then applies its rules, the same as for the web app: per-folder
// permissions and hidden folders, a token never an administrator's, a
// `read` token reading only, quotas and their reservation, file type
// rules, the trash, the history and node_events, team spaces deleted,
// mounted spaces. Nothing of them is copied here.

// space is a space as GET /spaces lists it (types.ts, Space).
type space struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	ReadOnly bool   `json:"readOnly"`
	History  bool   `json:"history"`
}

// node is a file or a folder as the API sends it (types.ts, Node).
type node struct {
	ID         string `json:"id"`
	SpaceID    int64  `json:"spaceId"`
	Name       string `json:"name"`
	IsDir      bool   `json:"isDir"`
	Size       int64  `json:"size"`
	Mime       string `json:"mime"`
	ModifiedAt string `json:"modifiedAt"`
}

// apiError is a refusal of the API: its status and its code.
type apiError struct {
	Status int
	Code   string
}

func (e *apiError) Error() string { return fmt.Sprintf("api: %d %s", e.Status, e.Code) }

// asFS turns a refusal into the error the webdav package reads: not found
// (404), not allowed (403) or already there (a name taken).
func asFS(err error) error {
	var ae *apiError
	if !errors.As(err, &ae) {
		return err
	}
	switch {
	case ae.Status == http.StatusNotFound:
		return fmt.Errorf("%w: %w", os.ErrNotExist, err)
	case ae.Status == http.StatusUnprocessableEntity && ae.Code == "validation":
		return err
	case ae.Status == http.StatusForbidden:
		return fmt.Errorf("%w: %w", os.ErrPermission, err)
	}
	return err
}

// client calls the API as the person of one WebDAV request, through the
// loopback bound to it (Host.APIFor): the core sets the token, the client's
// address and its forwarded headers on every call; of the headers set here
// only those of the content reach the API.
type client struct {
	rt http.RoundTripper
}

func (c *client) do(ctx context.Context, method, p string, body io.Reader, size int64, hdr http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://orrby.internal"+p, body)
	if err != nil {
		return nil, err
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	if body != nil {
		req.ContentLength = size
	}
	return c.rt.RoundTrip(req)
}

// readError reads a refusal of the API.
func readError(resp *http.Response) error {
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body)
	_ = resp.Body.Close()
	return &apiError{Status: resp.StatusCode, Code: body.Error.Code}
}

// call sends a JSON request and decodes a JSON answer into out (when not nil).
func (c *client) call(ctx context.Context, method, p string, in, out any) error {
	var body io.Reader
	size := int64(0)
	hdr := http.Header{}
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, size = bytes.NewReader(b), int64(len(b))
		hdr.Set("Content-Type", "application/json")
	}
	resp, err := c.do(ctx, method, p, body, size, hdr)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return readError(resp)
	}
	defer func() { _ = resp.Body.Close() }()
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *client) spaces(ctx context.Context) ([]space, error) {
	var out struct {
		Spaces []space `json:"spaces"`
	}
	err := c.call(ctx, http.MethodGet, "/api/v1/spaces", nil, &out)
	return out.Spaces, err
}

// entriesPath is the lean reading of a folder, or of a space's root when
// folderID is "" (GET .../entries).
func entriesPath(spaceID int64, folderID string, q url.Values) string {
	p := "/api/v1/spaces/" + strconv.FormatInt(spaceID, 10) + "/entries"
	if folderID != "" {
		p = "/api/v1/nodes/" + url.PathEscape(folderID) + "/entries"
	}
	return p + "?" + q.Encode()
}

type entriesPage struct {
	Children []node `json:"children"`
	Next     string `json:"next"`
}

// entries reads a page of a folder after the name after: the API leaves
// out what the person may not see; next is "" on the last page.
func (c *client) entries(ctx context.Context, spaceID int64, folderID, after string) ([]node, string, error) {
	var out entriesPage
	err := c.call(ctx, http.MethodGet, entriesPath(spaceID, folderID, url.Values{"after": {after}}), nil, &out)
	return out.Children, out.Next, err
}

// lookup finds the entry of a folder named name; nil when the person sees
// none.
func (c *client) lookup(ctx context.Context, spaceID int64, folderID, name string) (*node, error) {
	var out entriesPage
	if err := c.call(ctx, http.MethodGet, entriesPath(spaceID, folderID, url.Values{"name": {name}}), nil, &out); err != nil {
		return nil, err
	}
	for i := range out.Children {
		if sameName(name, out.Children[i].Name) {
			return &out.Children[i], nil
		}
	}
	return nil, nil
}

// restore takes a node back from the trash, to where it was.
func (c *client) restore(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, "/api/v1/nodes/"+url.PathEscape(id)+"/restore", nil, nil)
}

func nullable(id string) *string {
	if id == "" {
		return nil
	}
	return &id
}

func (c *client) mkdir(ctx context.Context, spaceID int64, parentID, name string) error {
	in := map[string]any{"spaceId": spaceID, "parentId": nullable(parentID), "name": name, "onConflict": "error"}
	return c.call(ctx, http.MethodPost, "/api/v1/nodes", in, nil)
}

// update renames a node, moves it to another folder of its space (parent
// set), or both.
func (c *client) update(ctx context.Context, id string, name *string, parent *string, moved bool) error {
	in := map[string]any{}
	if name != nil {
		in["name"] = *name
	}
	if moved {
		in["parentId"] = parent
	}
	return c.call(ctx, http.MethodPatch, "/api/v1/nodes/"+url.PathEscape(id), in, nil)
}

// trash puts a node in the trash, as the web app's "Delete" does.
func (c *client) trash(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "/api/v1/nodes/"+url.PathEscape(id), nil, nil)
}

// download opens a file's content from offset.
func (c *client) download(ctx context.Context, id string, offset int64) (io.ReadCloser, error) {
	hdr := http.Header{}
	if offset > 0 {
		hdr.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	resp, err := c.do(ctx, http.MethodGet, "/api/v1/nodes/"+url.PathEscape(id)+"/download", nil, 0, hdr)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, readError(resp)
	}
	if offset > 0 && resp.StatusCode != http.StatusPartialContent {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("download %s from %d: status %d", id, offset, resp.StatusCode)
	}
	return resp.Body, nil
}

// upload is one file sent through the API's resumable upload (tus): begin
// creates it (every check of a new upload: permission, file type, quota
// and its reservation), send gives its bytes and finishes it.
type upload struct {
	c        *client
	location string
}

func tusMeta(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			continue
		}
		parts = append(parts, pairs[i]+" "+base64.StdEncoding.EncodeToString([]byte(pairs[i+1])))
	}
	return strings.Join(parts, ",")
}

// begin creates the upload; done is true (with the node made) when the
// file is empty, which the API finishes at once.
func (c *client) begin(ctx context.Context, spaceID int64, parentID, name, mime, replaceID string, size int64) (*upload, bool, error) {
	hdr := http.Header{}
	hdr.Set("Tus-Resumable", "1.0.0")
	hdr.Set("Upload-Length", strconv.FormatInt(size, 10))
	hdr.Set("Upload-Metadata", tusMeta("filename", name, "spaceId", strconv.FormatInt(spaceID, 10),
		"parentId", parentID, "filetype", mime, "replaceId", replaceID))
	resp, err := c.do(ctx, http.MethodPost, "/api/v1/upload/", http.NoBody, 0, hdr)
	if err != nil {
		return nil, false, err
	}
	if resp.StatusCode >= 400 {
		return nil, false, readError(resp)
	}
	_ = resp.Body.Close()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || loc.Path == "" {
		return nil, false, fmt.Errorf("upload of %q: no location", name)
	}
	return &upload{c: c, location: loc.Path}, resp.Header.Get("Orrby-Node-Id") != "", nil
}

// send gives the upload its size bytes from body and finishes it.
func (u *upload) send(ctx context.Context, body io.Reader, size int64) error {
	hdr := http.Header{}
	hdr.Set("Tus-Resumable", "1.0.0")
	hdr.Set("Upload-Offset", "0")
	hdr.Set("Content-Type", "application/offset+octet-stream")
	resp, err := u.c.do(ctx, http.MethodPatch, u.location, body, size, hdr)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return readError(resp)
	}
	_ = resp.Body.Close()
	return nil
}

// cancel ends an upload that will not be finished, so that its reserved
// room is given back at once.
func (u *upload) cancel() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	hdr := http.Header{}
	hdr.Set("Tus-Resumable", "1.0.0")
	if resp, err := u.c.do(ctx, http.MethodDelete, u.location, nil, 0, hdr); err == nil {
		_ = resp.Body.Close()
	}
}
