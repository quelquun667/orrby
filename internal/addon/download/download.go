// Package download holds the headers a file answer carries so that a browser
// never runs it: the sandbox CSPs and the Content-Disposition with the
// file's name. It uses the standard library only, so that the core
// (internal/httpfile) and the addons (the WebDAV reader) give the same
// headers from one copy: an addon reaches the rest of the core through
// addon.Host only (internal/addon/guard_test.go).
package download

import (
	"fmt"
	"strings"
)

// CSPs of a file answer: ContentCSP for the content shown in the browser,
// DownloadCSP for a download.
const (
	ContentCSP  = "sandbox; default-src 'none'"
	DownloadCSP = "sandbox"
)

// Attachment is the Content-Disposition of a download.
func Attachment(name string) string { return Disposition("attachment", name) }

// Disposition is a Content-Disposition of kind (attachment or inline) for
// the file name: the name in RFC 5987 form, with an ASCII fallback for old
// clients.
func Disposition(kind, name string) string {
	var fallback, encoded strings.Builder
	for _, r := range name {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '\\' && r != '%' {
			fallback.WriteRune(r)
		} else {
			fallback.WriteByte('_')
		}
	}
	for i := range len(name) {
		c := name[i]
		if isAttrChar(c) {
			encoded.WriteByte(c)
		} else {
			fmt.Fprintf(&encoded, "%%%02X", c)
		}
	}
	return kind + `; filename="` + fallback.String() + `"; filename*=UTF-8''` + encoded.String()
}

func isAttrChar(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	}
	return strings.IndexByte("!#$&+-.^_`|~", c) >= 0
}
