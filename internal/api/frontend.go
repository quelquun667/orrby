package api

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// spaFallback is the page adapter-static writes for routes that are not
// files: the app shell, which then routes in the browser.
const spaFallback = "200.html"

// buildDir is the folder of the build's own files (scripts, styles, version
// marker). Nothing in it is an app route.
const buildDir = "_app/"

// gzSuffix names the gzip copy of a file of the build, written by
// web/scripts/precompress.mjs at build time (only when it is smaller).
const gzSuffix = ".gz"

// frontendHandler serves the built frontend. A path matching a file is served
// as is; any other path gets the app shell so client-side routing works,
// except a missing file under _app/, which is a 404. A
// file with a gzip copy in the build is sent as that copy (Content-Encoding:
// gzip) to a browser that accepts it. The release build keeps only the gzip
// copy of most files (precompress.mjs --drop, to keep the image small): a
// browser that does not take gzip gets it decompressed on the fly. Only the
// frontend: the file routes of the API send files as they are (mostly
// compressed already, or binary).
func frontendHandler(files fs.FS) http.Handler {
	shell, shellErr := fs.ReadFile(files, spaFallback)
	shellGz, gzErr := fs.ReadFile(files, spaFallback+gzSuffix)
	// The shell boots the app with an inline script: allow exactly that one.
	shellCSP := contentSecurityPolicy(inlineScriptHashes(shell))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		info, err := fs.Stat(files, name)
		isFile := err == nil && !info.IsDir()
		gzOnly := false
		if !isFile && name != "" {
			if gi, gerr := fs.Stat(files, name+gzSuffix); gerr == nil && !gi.IsDir() {
				isFile, gzOnly = true, true
			}
		}
		if isFile {
			if strings.HasPrefix(name, "_app/immutable/") {
				// Content-hashed file names: safe to cache forever.
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
				// No modification time in the embedded build: an ETag from the
				// content lets the browser revalidate with a 304.
				if tag := etagOf(files, name, acceptsGzip(r.Header.Get("Accept-Encoding"))); tag != "" {
					w.Header().Set("ETag", tag)
				}
			}
			if serveGzip(w, r, files, name) {
				return
			}
			if gzOnly {
				if etagMatches(r, w.Header().Get("ETag")) {
					w.WriteHeader(http.StatusNotModified)
					return
				}
				serveGunzipped(w, r, files, name)
				return
			}
			// ServeContent sets no type of its own when one is there.
			if ctype, ok := buildTypes[path.Ext(name)]; ok {
				w.Header().Set("Content-Type", ctype)
			}
			// name cannot escape: path.Clean dropped any "..", and files is an
			// fs.FS (the embedded build), which rejects invalid paths anyway.
			http.ServeFileFS(w, r, files, name) //nolint:gosec // see above
			return
		}

		// A build file that does not exist (a tab older than the server asking
		// for a chunk of the previous build) is a 404, not the app shell: the
		// browser would get HTML with status 200 for a script.
		if strings.HasPrefix(name, buildDir) {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		if shellErr != nil {
			http.Error(w, "Frontend not built: run `make build`.", http.StatusServiceUnavailable)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		// The page of a link (/s/{token}) is already no-store (linkHeaders).
		if h.Get("Cache-Control") == "" {
			h.Set("Cache-Control", "no-cache")
		}
		h.Set("Content-Security-Policy", shellCSP)
		body := shell
		if gzErr == nil {
			h.Add("Vary", "Accept-Encoding")
			if acceptsGzip(r.Header.Get("Accept-Encoding")) {
				h.Set("Content-Encoding", "gzip")
				body = shellGz
			}
		}
		h.Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
	})
}

// etags memoizes etagOf: the build is embedded, so a file never changes.
var etags sync.Map

// etagOf is a strong validator for a file of the build, from the bytes the
// server keeps (the gzip copy when there is one). The tag also says which
// form is sent: the gzip copy, or the bytes decompressed or as stored.
// Empty when the file cannot be read.
func etagOf(files fs.FS, name string, gzip bool) string {
	stored, hasGz := name+gzSuffix, true
	if _, err := fs.Stat(files, stored); err != nil {
		stored, hasGz = name, false
	}
	key := stored
	v, ok := etags.Load(key)
	if !ok {
		b, err := fs.ReadFile(files, stored)
		if err != nil {
			return ""
		}
		sum := sha256.Sum256(b)
		v = hex.EncodeToString(sum[:16])
		etags.Store(key, v)
	}
	tag := v.(string)
	if hasGz && !gzip {
		tag += "-id"
	}
	return `"` + tag + `"`
}

// etagMatches reports whether If-None-Match names the tag (or is "*").
func etagMatches(r *http.Request, tag string) bool {
	if tag == "" {
		return false
	}
	for part := range strings.SplitSeq(r.Header.Get("If-None-Match"), ",") {
		part = strings.TrimPrefix(strings.TrimSpace(part), "W/")
		if part == tag || part == "*" {
			return true
		}
	}
	return false
}

// serveGzip answers the gzip copy of name, if the build has one and the
// browser accepts gzip; false when it did not answer.
func serveGzip(w http.ResponseWriter, r *http.Request, files fs.FS, name string) bool {
	f, err := files.Open(name + gzSuffix)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	h := w.Header()
	// The answer depends on Accept-Encoding, whichever copy is sent.
	h.Add("Vary", "Accept-Encoding")
	rs, ok := f.(io.ReadSeeker)
	if !ok || !acceptsGzip(r.Header.Get("Accept-Encoding")) {
		return false
	}
	h.Set("Content-Type", contentTypeOf(name))
	h.Set("Content-Encoding", "gzip")
	// A range would be of the compressed bytes: send the whole copy.
	r.Header.Del("Range")
	var mod time.Time
	if info, err := f.Stat(); err == nil {
		mod = info.ModTime()
	}
	http.ServeContent(w, r, name, mod, rs)
	return true
}

// serveGunzipped answers a file the build keeps only as its gzip copy, to a
// browser that does not accept gzip: decompressed while it is sent, whole
// (no range, no length known in advance).
func serveGunzipped(w http.ResponseWriter, r *http.Request, files fs.FS, name string) {
	f, err := files.Open(name + gzSuffix)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	if err != nil {
		http.Error(w, "Broken frontend build: rebuild it.", http.StatusInternalServerError)
		return
	}
	defer func() { _ = zr.Close() }()
	h := w.Header()
	h.Set("Content-Type", contentTypeOf(name))
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	// Built files are a few MB at most: no bound beyond the build itself.
	_, _ = io.Copy(w, zr) //nolint:gosec // decompresses our own embedded build, not user input
}

// buildTypes are the types of the build's files that the machine's own table
// may not know: the Docker image has no /etc/mime.types, and Go's built-in
// table has no ".webmanifest". Without it a browser would get the manifest as
// application/octet-stream and refuse to install the app (owner's decision,
// 2026-12-03: Orrby installs as an app).
var buildTypes = map[string]string{
	".webmanifest": "application/manifest+json",
}

// contentTypeOf is the type of a file of the build, from its extension.
func contentTypeOf(name string) string {
	ext := path.Ext(name)
	if ctype, ok := buildTypes[ext]; ok {
		return ctype
	}
	if ctype := mime.TypeByExtension(ext); ctype != "" {
		return ctype
	}
	return "application/octet-stream"
}

// acceptsGzip reports whether an Accept-Encoding header accepts gzip: named
// (or x-gzip) with a weight above 0. "*" is not taken for it.
func acceptsGzip(header string) bool {
	for part := range strings.SplitSeq(header, ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		coding = strings.ToLower(strings.TrimSpace(coding))
		if coding != "gzip" && coding != "x-gzip" {
			continue
		}
		q := 1.0
		for p := range strings.SplitSeq(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				var err error
				if q, err = strconv.ParseFloat(strings.TrimSpace(v), 64); err != nil {
					q = 0
				}
			}
		}
		return q > 0
	}
	return false
}
