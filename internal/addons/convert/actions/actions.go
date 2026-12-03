// Package actions is the catalogue of the Convert addon's conversions: one
// file per action, each saying which files it takes, which options a person
// may choose, how they become ffmpeg's arguments, and what it makes.
//
// It holds no I/O and imports the standard library only, so that two sides
// compile the same catalogue: the addon (the menu, the checks before a task)
// and the Tools server (internal/tools), which builds ffmpeg's arguments
// itself from an action's id and validated numbers. Orrby never sends ffmpeg
// an argument, and nothing a person types reaches one.
//
// Adding an action is a new file here whose init calls add, plus its FR/EN
// label in the web app.
package actions

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Family is the kind of file an action reads.
type Family string

// The families of the first conversions (owner's decision, 2026-11-20).
const (
	Image Family = "image"
	Video Family = "video"
	Audio Family = "audio"
)

// ErrBadOption is returned for options an action does not take, or out of
// their range.
var ErrBadOption = errors.New("actions: invalid option")

// Options are what a person may choose, already parsed: numbers only.
type Options struct {
	// MaxSide caps the largest side of a picture, in pixels (0: kept). A
	// picture is never enlarged.
	MaxSide int `json:"maxSide,omitempty"`
}

// The range of Options.MaxSide.
const (
	MinSide = 16
	MaxSide = 8192
)

// Media is what a probe of the input says, for the arguments.
type Media struct {
	Width, Height int
	// Duration in seconds, 0 when unknown (a picture).
	Duration float64
	// Codec is the decoder of the stream ("mjpeg", "png"...).
	Codec string
	// Deep says the decoded picture may hold more than 8 bits of colour
	// per pixel and channel, or an alpha channel: everything but the
	// common 8-bit opaque formats (pixel formats the Tools server knows).
	Deep bool
}

// Action is one conversion.
type Action struct {
	// ID is stable: it is stored in the tasks and named by the web app
	// ("image.webp").
	ID     string
	Family Family
	// Ext is the extension of what it makes (".webp") and MIME its type.
	Ext, MIME string
	// Inputs are the detected types of the files it reads.
	Inputs []string
	// Same lists the input types this action would leave in their format:
	// it is offered for them with a resize only (a JPEG to JPEG makes sense
	// smaller).
	Same []string
	// Resize says whether it takes Options.MaxSide.
	Resize bool
	// Stream is the type of stream the input must have ("video" for a
	// picture too, as ffprobe reports it, or "audio").
	Stream string
	// Demuxers are the only container formats ffmpeg may open for it.
	Demuxers string
	// MaxInput is the largest input it takes, in bytes; MaxDuration the
	// longest, in seconds (0: no limit, a picture).
	MaxInput    int64
	MaxDuration float64
	// PixelCost and DeepPixelCost are the memory ffmpeg needs per decoded
	// pixel of a picture, plain (8 bits, opaque) or deep (Media.Deep), on
	// top of PictureOverhead (0: not a picture; the Tools server's general
	// cap on the size of a frame applies).
	PixelCost, DeepPixelCost int64
	// output returns the arguments after "-i <input>", from validated
	// options and the probe of the input.
	output func(o Options, m Media) []string
}

var catalogue []Action

// add registers a, from the init of its file.
func add(a Action) {
	if _, dup := Lookup(a.ID); dup || a.output == nil || a.Demuxers == "" || a.MaxInput <= 0 {
		panic("actions: bad or duplicate action " + a.ID)
	}
	catalogue = append(catalogue, a)
}

// All returns every action, ordered by id.
func All() []Action {
	out := slices.Clone(catalogue)
	slices.SortFunc(out, func(a, b Action) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Lookup returns the action id.
func Lookup(id string) (Action, bool) {
	for _, a := range catalogue {
		if a.ID == id {
			return a, true
		}
	}
	return Action{}, false
}

// FamilyOf returns the family of a detected type, "" when no action reads it.
func FamilyOf(mime string) Family {
	mime = BaseType(mime)
	for _, a := range catalogue {
		if slices.Contains(a.Inputs, mime) {
			return a.Family
		}
	}
	return ""
}

// For returns the actions that read files of the detected type mime,
// ordered by id. Those that keep its format need a size (NeedsResize).
func For(mime string) []Action {
	var out []Action
	for _, a := range All() {
		if a.Takes(mime) {
			out = append(out, a)
		}
	}
	return out
}

// NeedsResize reports whether a on a file of type mime only makes sense
// with a resize: it keeps the format.
func (a Action) NeedsResize(mime string) bool {
	return slices.Contains(a.Same, BaseType(mime))
}

// Takes reports whether a reads files of type mime.
func (a Action) Takes(mime string) bool { return slices.Contains(a.Inputs, BaseType(mime)) }

// Validate checks o for a, on a file of type mime ("" skips the check of
// the format kept).
func (a Action) Validate(o Options, mime string) error {
	if o.MaxSide != 0 {
		if !a.Resize {
			return fmt.Errorf("%w: %s takes no size", ErrBadOption, a.ID)
		}
		if o.MaxSide < MinSide || o.MaxSide > MaxSide {
			return fmt.Errorf("%w: the size must be from %d to %d pixels", ErrBadOption, MinSide, MaxSide)
		}
	}
	if mime != "" && o.MaxSide == 0 && a.NeedsResize(mime) {
		return fmt.Errorf("%w: %s keeps the format of this file: a size is needed", ErrBadOption, a.ID)
	}
	return nil
}

// Output returns ffmpeg's arguments after the input, once o is valid.
func (a Action) Output(o Options, m Media) ([]string, error) {
	if err := a.Validate(o, ""); err != nil {
		return nil, err
	}
	return a.output(o, m), nil
}

// BaseType is mime without its parameters, in lowercase.
func BaseType(mime string) string {
	mime, _, _ = strings.Cut(mime, ";")
	return strings.ToLower(strings.TrimSpace(mime))
}

// fitInside is the scale filter that brings a picture inside a square of
// side pixels, its proportions kept, never enlarged.
func fitInside(side int) string {
	s := strconv.Itoa(side)
	return "scale=w='min(" + s + ",iw)':h='min(" + s + ",ih)':force_original_aspect_ratio=decrease"
}

// PictureOverhead is the memory a picture's conversion needs besides its
// pixels: ffmpeg itself, whatever the size, and room for the Tools server
// beside it.
const PictureOverhead = 128 << 20

// MaxPixels is the largest picture, in decoded pixels, a converts within
// memory bytes (MaxPixelsFor); 0 when a reads no picture.
func (a Action) MaxPixels(memory int64, deep bool) int64 {
	cost := a.PixelCost
	if deep {
		cost = a.DeepPixelCost
	}
	if cost <= 0 {
		return 0
	}
	return max(0, memory-PictureOverhead) / cost
}

// Input returns ffmpeg's options before the input, for the decoder: a JPEG
// made smaller is decoded at 1/2, 1/4 or 1/8 of its size (-lowres) when
// that still leaves its largest side at least the size asked, so a large
// photo needs a fraction of the memory.
func (a Action) Input(o Options, m Media) []string {
	if l := a.lowres(o, m); l > 0 {
		return []string{"-lowres", strconv.Itoa(l)}
	}
	return nil
}

// DecodedPixels is how many pixels the decoder makes of the picture m,
// with the reduction of Input.
func (a Action) DecodedPixels(o Options, m Media) int64 {
	l := a.lowres(o, m)
	return int64(shrink(m.Width, l)) * int64(shrink(m.Height, l))
}

// lowres is the reduction of Input: 0 to 3 halvings of each side.
func (a Action) lowres(o Options, m Media) int {
	if a.Family != Image || o.MaxSide <= 0 || m.Codec != "mjpeg" {
		return 0
	}
	side, l := max(m.Width, m.Height), 0
	for l < 3 && shrink(side, l+1) >= o.MaxSide {
		l++
	}
	return l
}

// shrink is a side halved l times, as the JPEG decoder rounds it (up).
func shrink(side, l int) int { return (side + 1<<l - 1) >> l }

// seconds is a duration for ffmpeg's -t.
func seconds(s float64) string { return strconv.FormatFloat(s, 'f', -1, 64) }
