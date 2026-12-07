package calobj

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/quelquun667/orrby/internal/addon/ical"
)

// ImportUID is the UID an import gives a component written without one
// (a PUT still needs one): drawn from the text it came with, so that the
// same file imported twice names it the same way. It ends in "@orrby",
// as the UIDs Orrby makes do.
func ImportUID(text []byte) string {
	sum := sha256.Sum256(text)
	return "import-" + hex.EncodeToString(sum[:16]) + "@orrby"
}

// SetUID gives the master and every override of r the UID uid, its line
// first in each, in place of any UID line they had.
func (r *Resource) SetUID(uid string) {
	for _, c := range append([]*ical.Component{r.Master}, r.Overrides...) {
		if c == nil {
			continue
		}
		props := make([]ical.Prop, 0, len(c.Props)+1)
		props = append(props, ical.Prop{Name: "UID", Value: ical.Escape(uid)})
		for _, p := range c.Props {
			if p.Name != "UID" {
				props = append(props, p)
			}
		}
		c.Props = props
	}
	r.UID = uid
}
