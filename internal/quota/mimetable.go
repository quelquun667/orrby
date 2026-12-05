package quota

import (
	"mime"
	"sort"
	"strings"
)

// mimeTable is the type of each common extension, built into the binary so
// that a rule on a type ("video/*") refuses the same files on every machine:
// the Docker image has no /etc/mime.types, and Go's own table knows few
// types (owner's decision, 2026-11-25). The types are those internal/preview
// names, where it names one.
var mimeTable = map[string]string{
	// Video.
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/quicktime", ".qt": "video/quicktime",
	".mkv": "video/x-matroska", ".avi": "video/x-msvideo", ".wmv": "video/x-ms-wmv", ".webm": "video/webm",
	".flv": "video/x-flv", ".mpg": "video/mpeg", ".mpeg": "video/mpeg", ".3gp": "video/3gpp",
	".3g2": "video/3gpp2", ".ogv": "video/ogg", ".mts": "video/mp2t", ".m2ts": "video/mp2t",
	// Audio.
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".aac": "audio/aac", ".wav": "audio/wav",
	".flac": "audio/flac", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg",
	".wma": "audio/x-ms-wma", ".aif": "audio/aiff", ".aiff": "audio/aiff", ".mid": "audio/midi",
	".midi": "audio/midi", ".amr": "audio/amr",
	// Images.
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif",
	".webp": "image/webp", ".bmp": "image/bmp", ".tif": "image/tiff", ".tiff": "image/tiff",
	".heic": "image/heic", ".heif": "image/heif", ".avif": "image/avif", ".ico": "image/vnd.microsoft.icon",
	".svg": "image/svg+xml",
	// Archives and disk images.
	".zip": "application/zip", ".7z": "application/x-7z-compressed", ".rar": "application/vnd.rar",
	".tar": "application/x-tar", ".gz": "application/gzip", ".tgz": "application/gzip",
	".bz2": "application/x-bzip2", ".xz": "application/x-xz", ".zst": "application/zstd",
	".iso": "application/x-iso9660-image", ".cab": "application/vnd.ms-cab-compressed",
	// Programs and scripts.
	".exe": "application/x-msdos-program", ".com": "application/x-msdos-program",
	".bat": "application/x-msdos-program", ".cmd": "application/x-msdos-program",
	".scr": "application/x-msdos-program", ".msi": "application/x-msi",
	".sh": "application/x-sh", ".ps1": "application/x-powershell", ".vbs": "application/x-vbscript",
	".app": "application/x-apple-app", ".dmg": "application/x-apple-diskimage",
	".apk": "application/vnd.android.package-archive", ".jar": "application/java-archive",
	".deb": "application/vnd.debian.binary-package", ".rpm": "application/x-rpm",
	// Documents.
	".pdf": "application/pdf", ".doc": "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls":  "application/vnd.ms-excel",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".ppt":  "application/vnd.ms-powerpoint",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".odt":  "application/vnd.oasis.opendocument.text", ".ods": "application/vnd.oasis.opendocument.spreadsheet",
	".odp": "application/vnd.oasis.opendocument.presentation", ".rtf": "application/rtf",
	".epub": "application/epub+zip", ".txt": "text/plain", ".md": "text/markdown", ".csv": "text/csv",
	// 3D models.
	".stl": "model/stl", ".obj": "model/obj", ".3mf": "model/3mf", ".gltf": "model/gltf+json",
	".glb": "model/gltf-binary",
}

// RegisterMimeTypes adds the built-in table to Go's (mime.AddExtensionType),
// so that every part of Orrby (the explorer's types, the previews) sees the
// same types on every machine. Called once, at start.
func RegisterMimeTypes() error {
	exts := make([]string, 0, len(mimeTable))
	for ext := range mimeTable {
		exts = append(exts, ext)
	}
	sort.Strings(exts)
	for _, ext := range exts {
		if err := mime.AddExtensionType(ext, mimeTable[ext]); err != nil {
			return err
		}
	}
	return nil
}

// typeOfExtension is the type of ext (".mkv", any case): the built-in table
// first, then Go's (which, after RegisterMimeTypes, holds the table too).
func typeOfExtension(ext string) string {
	ext = strings.ToLower(ext)
	if ext == "" {
		return ""
	}
	if t, ok := mimeTable[ext]; ok {
		return t
	}
	t := mime.TypeByExtension(ext)
	if i := strings.IndexByte(t, ';'); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	return strings.ToLower(t)
}
