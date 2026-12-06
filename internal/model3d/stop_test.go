package model3d

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// nthCtx is a context that is done from its nth look at Err: a stop at an
// exact point of a reader, whatever the speed of the machine.
type nthCtx struct {
	context.Context
	at    int // the look that finds it done; 0: never
	looks int
}

func (c *nthCtx) Err() error {
	c.looks++
	if c.at > 0 && c.looks >= c.at {
		return context.Canceled
	}
	return nil
}

// countedAt counts the reads of a source.
type countedAt struct {
	r     *bytes.Reader
	reads int
}

func (c *countedAt) ReadAt(p []byte, off int64) (int, error) {
	c.reads++
	return c.r.ReadAt(p, off)
}

// stopAt reads data with a context done from its nth look: the error, the
// looks it took, and the reads of the source.
func stopAt(data []byte, f Format, n int) (looks, reads int, err error) {
	ctx := &nthCtx{Context: context.Background(), at: n}
	src := &countedAt{r: bytes.NewReader(data)}
	_, err = ReadContext(ctx, src, int64(len(data)), f, DefaultLimits)
	return ctx.looks, src.reads, err
}

// A stop is never a broken file: whatever the look that finds the context
// done, in every format, the error is the context's and not ErrCorrupt (a
// thumbnail given up on would be noted "file is damaged" for good).
func TestReadContextStopIsNeverCorrupt(t *testing.T) {
	var cases []crossCase
	for _, c := range crossCases(t) {
		if c.Want == "ok" {
			cases = append(cases, c)
		}
	}
	if len(cases) < 8 {
		t.Fatalf("%d cases to stop", len(cases))
	}
	for _, c := range cases {
		if len(c.Data) > 1<<20 {
			continue
		}
		f := crossFormats[c.Format]
		total, _, _ := stopAt(c.Data, f, 0)
		// Every look of a short read; of a long one, about 40 of them (the first and
		// the last among them): each stop costs a read of the file.
		for n := 1; n <= total; n += max(1, total/20) {
			for _, at := range []int{n, total + 1 - n} {
				_, _, err := stopAt(c.Data, f, at)
				if !errors.Is(err, context.Canceled) || errors.Is(err, ErrCorrupt) || errors.Is(err, ErrTooLarge) {
					t.Fatalf("%s: stopped at look %d of %d: %v", c.Name, at, total, err)
				}
			}
		}
	}
}

// The loops that do not read look at the context too: a glTF of 524 287
// empty node visits, and a 3MF of 262 144 instances of one triangle, stop
// at the first looks after the reads, not at the end of their walk.
func TestReadContextStopsLoopsThatDoNotRead(t *testing.T) {
	var comps strings.Builder
	comps.WriteString(`<object id="1"><mesh><vertices><vertex x="0" y="0" z="0"/><vertex x="1" y="0" z="0"/><vertex x="0" y="1" z="0"/></vertices>` +
		`<triangles><triangle v1="0" v2="1" v3="2"/></triangles></mesh></object>`)
	for i := 2; i <= 19; i++ {
		fmt.Fprintf(&comps, `<object id="%d"><components><component objectid="%d"/><component objectid="%d"/></components></object>`, i, i-1, i-1)
	}
	model := crossZip(t, [2]string{"_rels/.rels", crossRels + crossRel("/3D/3dmodel.model") + `</Relationships>`},
		[2]string{"3D/3dmodel.model", crossModel(comps.String(), `<item objectid="19"/>`)})
	for _, c := range []struct {
		name string
		data []byte
		f    Format
	}{
		{"glTF visits", sharedNodes(19), GLTF},
		{"3MF instances", model, ThreeMF},
	} {
		total, reads, _ := stopAt(c.data, c.f, 0)
		// The reads look once each; the loops look every 1 024 steps, so the
		// first look past the reads is a step of a loop.
		if total < reads+100 {
			t.Fatalf("%s: %d looks for %d reads: the loop does not look", c.name, total, reads)
		}
		looks, _, err := stopAt(c.data, c.f, reads+3)
		// ReadContext looks once more when the reader is back.
		if !errors.Is(err, context.Canceled) || looks != reads+4 {
			t.Errorf("%s: %d looks (error %v), want %d: stopped at the third past the %d reads", c.name, looks, err, reads+4, reads)
		}
	}
}

// The files of fuzz seeds and of the cross table that took long to read
// before the limits stop at once, whatever the format: a context done
// before the first read is the only error.
func TestReadContextDoneBeforeAnyRead(t *testing.T) {
	data, err := os.ReadFile(crossFile)
	if err != nil {
		t.Fatal(err)
	}
	var all []crossCase
	if err := json.Unmarshal(data, &all); err != nil {
		t.Fatal(err)
	}
	for _, c := range all {
		_, reads, err := stopAt(c.Data, crossFormats[c.Format], 1)
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrCorrupt) || reads != 0 {
			t.Errorf("%s: %v after %d reads", c.Name, err, reads)
		}
	}
}
