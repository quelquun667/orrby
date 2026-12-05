// Package preview decides what a file is from its content (Detect), how the
// viewer may receive it (View), and makes the thumbnails of images (Make).
// Everything here is pure: the worker that runs it and the routes that serve
// its results are in internal/api (previews.go).
package preview

import (
	"bytes"
	"encoding/binary"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
)

// HeadSize is how many bytes Detect looks at: the most a scan or a finish
// reads of a file to know its type, never the whole file.
const HeadSize = 3 << 10

// ReadHead reads at most HeadSize bytes of r: fewer for a shorter file.
func ReadHead(r io.Reader) ([]byte, error) {
	buf := make([]byte, HeadSize)
	n, err := io.ReadFull(r, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}
	return buf[:n], err
}

// Octet is the type of bytes nothing recognises.
const Octet = "application/octet-stream"

// Types this package names.
const (
	PNG  = "image/png"
	JPEG = "image/jpeg"
	GIF  = "image/gif"
	WebP = "image/webp"
	AVIF = "image/avif"
	HEIC = "image/heic"
	SVG  = "image/svg+xml"
	PDF  = "application/pdf"
	HTML = "text/html"
	Text = "text/plain"
	MD   = "text/markdown"
	JSON = "application/json"

	// Audio and video a browser plays by itself; the viewer gives them a player.
	MP4      = "video/mp4"
	WebM     = "video/webm"
	OggVideo = "video/ogg"
	Matroska = "video/x-matroska"
	// QuickTime is not played by every browser; ffmpeg reads it.
	QuickTime = "video/quicktime"
	MP3       = "audio/mpeg"
	M4A       = "audio/mp4"
	OggAudio  = "audio/ogg"
	FLAC      = "audio/flac"
	WAV       = "audio/wav"
	AAC       = "audio/aac"

	// 3D models: the thumbnails of internal/model3d, the viewer's 3D view.
	STL     = "model/stl"
	OBJ     = "model/obj"
	ThreeMF = "model/3mf"
	GLTF    = "model/gltf+json"
	GLB     = "model/gltf-binary"
)

// modelByExt names the 3D models by their extension.
var modelByExt = map[string]string{".stl": STL, ".obj": OBJ, ".3mf": ThreeMF, ".gltf": GLTF, ".glb": GLB}

// IsModelName reports whether name has the extension of a 3D model (any
// case): a file stored before 1.5.0 under another type is one to read again.
func IsModelName(name string) bool {
	_, ok := modelByExt[strings.ToLower(path.Ext(name))]
	return ok
}

// textByExt names text files by their extension, once the content is known
// to be text: code, Markdown, data formats.
var textByExt = map[string]string{
	".md": MD, ".markdown": MD,
	".json": JSON, ".geojson": JSON,
	".go": "text/x-go", ".rs": "text/x-rust", ".py": "text/x-python", ".rb": "text/x-ruby",
	".js": "text/javascript", ".mjs": "text/javascript", ".cjs": "text/javascript",
	".ts": "text/x-typescript", ".tsx": "text/x-typescript", ".jsx": "text/javascript",
	".svelte": "text/x-svelte", ".vue": "text/x-vue",
	".c": "text/x-c", ".h": "text/x-c", ".cc": "text/x-c++", ".cpp": "text/x-c++", ".hpp": "text/x-c++",
	".java": "text/x-java", ".kt": "text/x-kotlin", ".swift": "text/x-swift", ".cs": "text/x-csharp",
	".php": "text/x-php", ".lua": "text/x-lua", ".sql": "text/x-sql",
	".sh": "text/x-shellscript", ".bash": "text/x-shellscript", ".zsh": "text/x-shellscript",
	".ps1": "text/x-powershell", ".bat": "text/x-msdos-batch",
	".css": "text/css", ".scss": "text/x-scss",
	".html": HTML, ".htm": HTML,
	".xml": "text/xml", ".svg": SVG,
	".yaml": "text/yaml", ".yml": "text/yaml", ".toml": "text/x-toml", ".ini": "text/plain",
	".csv": "text/csv", ".tsv": "text/tab-separated-values", ".log": Text, ".txt": Text,
	".diff": "text/x-diff", ".patch": "text/x-diff", ".dockerfile": "text/x-dockerfile",
	".makefile": "text/x-makefile", ".mk": "text/x-makefile",
}

// isoBrands are the ISO base media "ftyp" brands of still images.
var isoBrands = map[string]string{
	"avif": AVIF, "avis": AVIF,
	"heic": HEIC, "heix": HEIC, "hevc": HEIC, "hevx": HEIC, "heim": HEIC, "heis": HEIC,
	"mif1": HEIC, "msf1": HEIC,
}

// mediaBrands are the ISO base media "ftyp" brands of video and audio files.
var mediaBrands = map[string]string{
	"isom": MP4, "iso2": MP4, "iso4": MP4, "iso5": MP4, "iso6": MP4, "mp41": MP4, "mp42": MP4,
	"avc1": MP4, "dash": MP4, "M4V ": MP4, "M4VH": MP4, "M4VP": MP4, "f4v ": MP4, "MSNV": MP4,
	"qt  ": QuickTime,
	"M4A ": M4A, "M4B ": M4A, "M4P ": M4A, "F4A ": M4A, "F4B ": M4A,
}

// Detect names the type of a file from its first bytes (at most HeadSize)
// and, only where the content cannot tell, its name: a page of HTML named
// photo.png is text/html, a PNG named notes.txt is image/png. The result has
// no parameters ("text/plain", never "text/plain; charset=utf-8").
func Detect(name string, head []byte) string {
	if len(head) > HeadSize {
		head = head[:HeadSize]
	}
	ext := strings.ToLower(path.Ext(name))
	if len(head) == 0 {
		if t, ok := textByExt[ext]; ok {
			return t
		}
		if t, ok := modelByExt[ext]; ok {
			return t
		}
		return byExtension(ext)
	}
	if t := magic(head); t != "" {
		// A file named like an audio book or a song, whose brand is the
		// generic one of video files, is audio.
		if t == MP4 && (ext == ".m4a" || ext == ".m4b") {
			return M4A
		}
		return t
	}
	t := bare(http.DetectContentType(head))
	switch t {
	case MP3:
		// The standard library calls anything that starts with "ID3" an MP3;
		// magic is stricter (a tag version of 0xff is not one), and what it
		// refused is not played.
		return Octet
	case Text, "text/xml", HTML:
		if looksLikeSVG(head) {
			return SVG
		}
		if t == HTML || t == "text/xml" {
			return t
		}
		// The 3D formats written as text (an ASCII STL, an OBJ, a glTF's
		// JSON) are named by their extension: their content alone says
		// "text" (owner's decision, 2026-12-05).
		if mt := modelByExt[ext]; mt == STL || mt == OBJ || mt == GLTF {
			return mt
		}
		if et, ok := textByExt[ext]; ok && et != HTML && et != SVG {
			return et
		}
		return Text
	case Octet, "application/zip":
		// A 3D extension names only the content it fits: bytes for an STL
		// (binary), a zip for a 3MF. An OBJ or a glTF is text, and a GLB is
		// known by its own first bytes (magic), whatever its name.
		if mt, ok := modelByExt[ext]; ok {
			if (mt == STL && t == Octet) || (mt == ThreeMF && t == "application/zip") {
				return mt
			}
			return t
		}
		// Content that only says "bytes" or "a zip": an office document, an
		// archive... the extension names it better, unless it names
		// something the viewer would show inline, which the content would
		// have told.
		if et := byExtension(ext); et != Octet && !Viewable(et) {
			return et
		}
	}
	return t
}

// magic recognises the formats http.DetectContentType does not, or not
// exactly as wanted.
func magic(h []byte) string {
	switch {
	case bytes.HasPrefix(h, []byte("%PDF-")):
		return PDF
	case len(h) >= 8 && bytes.HasPrefix(h, []byte("glTF")) && binary.LittleEndian.Uint32(h[4:8]) == 2:
		// A binary glTF of version 2: its magic, then its version.
		return GLB
	case len(h) >= 12 && bytes.Equal(h[:4], []byte("RIFF")) && bytes.Equal(h[8:12], []byte("WEBP")):
		return WebP
	case len(h) >= 12 && bytes.Equal(h[4:8], []byte("ftyp")):
		if t, ok := isoBrands[string(h[8:12])]; ok {
			return t
		}
		if t, ok := mediaBrands[string(h[8:12])]; ok {
			return t
		}
	case bytes.HasPrefix(h, []byte("\x1aE\xdf\xa3")):
		return ebmlType(h)
	case bytes.HasPrefix(h, []byte("OggS")):
		return oggType(h)
	case bytes.HasPrefix(h, []byte("fLaC")):
		return FLAC
	case len(h) >= 12 && bytes.Equal(h[:4], []byte("RIFF")) && bytes.Equal(h[8:12], []byte("WAVE")):
		return WAV
	case bytes.HasPrefix(h, []byte("ID3")) && len(h) >= 10 && h[3] < 0xff && h[4] < 0xff:
		return MP3
	case len(h) >= 4:
		return audioFrame(h)
	}
	return ""
}

// ebmlType tells WebM, which browsers play, from the rest of Matroska, which
// they mostly do not: the document type is written in the first bytes.
func ebmlType(h []byte) string {
	head := h[:min(len(h), 64)]
	if bytes.Contains(head, []byte("webm")) {
		return WebM
	}
	return Matroska
}

// oggType tells the Ogg files that carry sound from the ones that carry
// video, by the codec named in the first page.
func oggType(h []byte) string {
	head := h[:min(len(h), 128)]
	switch {
	case bytes.Contains(head, []byte("\x80theora")):
		return OggVideo
	case bytes.Contains(head, []byte("OpusHead")), bytes.Contains(head, []byte("\x01vorbis")),
		bytes.Contains(head, []byte("\x7fFLAC")), bytes.Contains(head, []byte("Speex   ")):
		return OggAudio
	}
	return ""
}

// audioFrame recognises a file that starts with the header of an MP3 or an
// AAC (ADTS) frame: eleven bits of sync, then a version, a layer, a bit rate
// and a sample rate that are all valid.
func audioFrame(h []byte) string {
	if h[0] != 0xff || h[1]&0xe0 != 0xe0 || h[2]>>4 == 0xf || (h[2]>>2)&3 == 3 {
		return ""
	}
	version, layer := (h[1]>>3)&3, (h[1]>>1)&3
	switch {
	case version == 1:
		return ""
	case layer == 0 && h[1]&0xf6 == 0xf0:
		return AAC
	case layer != 0:
		return MP3
	}
	return ""
}

// looksLikeSVG reports whether text starts, after an XML declaration,
// comments and a doctype, with an <svg element.
func looksLikeSVG(h []byte) bool {
	s := bytes.TrimLeft(h, "\xef\xbb\xbf \t\r\n")
	for range 16 {
		switch {
		case bytes.HasPrefix(s, []byte("<?")):
			s = after(s, "?>")
		case bytes.HasPrefix(s, []byte("<!--")):
			s = after(s, "-->")
		case bytes.HasPrefix(s, []byte("<!")):
			s = after(s, ">")
		default:
			return len(s) > 4 && bytes.EqualFold(s[:4], []byte("<svg")) &&
				strings.ContainsRune(" \t\r\n>/", rune(s[4]))
		}
		s = bytes.TrimLeft(s, " \t\r\n")
	}
	return false
}

func after(s []byte, end string) []byte {
	i := bytes.Index(s, []byte(end))
	if i < 0 {
		return nil
	}
	return s[i+len(end):]
}

func byExtension(ext string) string {
	if t := bare(mime.TypeByExtension(ext)); t != "" {
		return t
	}
	return Octet
}

// bare drops the parameters of a media type.
func bare(t string) string {
	if i := strings.IndexByte(t, ';'); i >= 0 {
		t = t[:i]
	}
	return strings.ToLower(strings.TrimSpace(t))
}

// IsText reports whether a type is text the viewer shows as such: code,
// Markdown, data, and HTML and SVG, which are never shown as documents.
func IsText(t string) bool {
	t = bare(t)
	if strings.HasPrefix(t, "text/") {
		return true
	}
	switch t {
	case JSON, SVG, "application/xml", "application/javascript", "application/x-yaml",
		"application/toml", "application/sql", "application/x-sh":
		return true
	}
	return strings.HasSuffix(t, "+json") || strings.HasSuffix(t, "+xml")
}

// inlineTypes are the only types the content route answers inline as
// themselves: formats a browser shows without running anything.
var inlineTypes = map[string]bool{PNG: true, JPEG: true, GIF: true, WebP: true, AVIF: true, PDF: true}

// playTypes are the audio and video types the content route answers inline
// as themselves, with Range, for the player of the viewer. The value is the
// type sent: the aliases that earlier versions stored are sent under the
// name browsers know. Matroska is not here: browsers play too few of its
// files, so it is a download.
var playTypes = map[string]string{
	MP4: MP4, WebM: WebM, OggVideo: OggVideo,
	MP3: MP3, M4A: M4A, OggAudio: OggAudio, FLAC: FLAC, WAV: WAV, AAC: AAC,
	"audio/wave": WAV,
}

// Playable reports whether t is a type of sound or picture in motion that the
// viewer plays.
func Playable(t string) bool {
	_, ok := playTypes[bare(t)]
	return ok
}

// Viewable reports whether View answers t inline.
func Viewable(t string) bool {
	_, inline := View(t)
	return inline
}

// View is how the viewer receives a file of type t: the Content-Type and
// whether it is inline. Images a browser draws, PDF, and the audio and video
// it plays are themselves; all
// text, HTML and SVG included, is text/plain (never a document that could
// run); everything else is an attachment of bytes.
func View(t string) (contentType string, inline bool) {
	t = bare(t)
	switch {
	case inlineTypes[t]:
		return t, true
	case Playable(t):
		return playTypes[t], true
	case IsText(t):
		return "text/plain; charset=utf-8", true
	}
	return Octet, false
}
