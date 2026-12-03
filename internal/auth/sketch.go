package auth

import (
	"hash/maphash"
	"math"
	"time"
)

// The sketch's size: sketchRows rows of sketchCols counters, in two
// generations: 2 × 4 × 16,384 × 2 bytes = 256 KiB per limiter, allocated the
// first time its table is full.
const (
	sketchRows = 4
	sketchCols = 1 << 14
	cellFull   = math.MaxUint16
)

// sketch counts attempts per key approximately, for the keys a full Limiter
// table leaves out: a count-min sketch of sketchRows rows of cols uint16
// cells, in two generations of one window each.
//
// Keys are hashed with maphash and a random seed per sketch, so nobody can
// pick keys that land on the cells of a given key: blocking keys means
// filling cells at random, most of them in every row.
//
// A key is never counted too low over its window. Each attempt adds 1 to one
// cell per row of the current generation, so a cell holds at least the
// attempts of every key that hashes to it, and the smallest of a key's cells
// in one generation is at least its attempts in that generation (a collision
// can only add). Undo takes 1 off the cells it added to, in its generation
// only. A full cell (cellFull) stays full, even on Undo, so it too can only
// count high. The estimate of a key is the sum of its two minima, one per
// generation: the current generation opened less than one window ago and the
// previous one covers the window before, so the estimate holds every attempt
// of the last window (and some older ones, which only makes it higher).
// Within any window, a key counted here thus gets at most max attempts.
//
// The current generation lasts one window from start, then becomes the
// previous one, and the oldest is cleared to be the new current one. After two
// windows without a rotation, both are cleared.
type sketch struct {
	window time.Duration
	cols   int // a power of two, at most 1<<16
	seed   maphash.Seed
	cells  [2][]uint16 // generation g is cells[g%2]; nil until first used
	gen    uint64      // the current generation, from 1
	start  time.Time   // when the current generation opened
}

func newSketch(window time.Duration, cols int) *sketch {
	return &sketch{window: window, cols: cols, seed: maphash.MakeSeed()}
}

// estimate returns at least the number of attempts counted for key in the
// last window, and, if that reaches max, how long until it can go down: the
// end of the generation holding the attempts that make it reach max.
func (s *sketch) estimate(key string, now time.Time, max int) (int, time.Duration) {
	s.rotate(now)
	if s.cells[0] == nil {
		return 0, 0
	}
	idx := s.index(key)
	cur, prev := s.min(s.gen, idx), s.min(s.gen-1, idx)
	switch {
	case cur >= max:
		return cur + prev, s.start.Add(2 * s.window).Sub(now)
	case cur+prev >= max:
		return cur + prev, s.start.Add(s.window).Sub(now)
	}
	return cur + prev, 0
}

// add counts one attempt for key in the current generation, and returns it.
// Call estimate first, at the same time: it rotates the generations.
func (s *sketch) add(key string, now time.Time) uint64 {
	if s.cells[0] == nil {
		s.cells[0] = make([]uint16, sketchRows*s.cols)
		s.cells[1] = make([]uint16, sketchRows*s.cols)
		s.gen, s.start = 1, now
	}
	c := s.cells[s.gen%2]
	for _, i := range s.index(key) {
		if c[i] != cellFull {
			c[i]++
		}
	}
	return s.gen
}

// remove gives back one attempt add counted for key in generation gen, if
// that generation is still kept.
func (s *sketch) remove(key string, gen uint64) {
	if s.cells[0] == nil || gen+1 < s.gen || gen > s.gen {
		return
	}
	c := s.cells[gen%2]
	for _, i := range s.index(key) {
		if c[i] != cellFull {
			c[i]--
		}
	}
}

func (s *sketch) rotate(now time.Time) {
	if s.cells[0] == nil || now.Before(s.start.Add(s.window)) {
		return
	}
	if now.Before(s.start.Add(2 * s.window)) {
		s.gen++
		s.start = s.start.Add(s.window)
		clear(s.cells[s.gen%2])
		return
	}
	s.gen += 2
	s.start = now
	clear(s.cells[0])
	clear(s.cells[1])
}

// min is the smallest of key's cells in generation gen (cells idx).
func (s *sketch) min(gen uint64, idx [sketchRows]int) int {
	c := s.cells[gen%2]
	m := int(cellFull)
	for _, i := range idx {
		m = min(m, int(c[i]))
	}
	return m
}

// index is the cell of key in each row: 16 bits of its hash per row.
func (s *sketch) index(key string) [sketchRows]int {
	h := maphash.String(s.seed, key)
	var idx [sketchRows]int
	for r := range idx {
		idx[r] = r*s.cols + int(h>>(16*r))&(s.cols-1) //nolint:gosec // masked to cols-1, below 1<<16
	}
	return idx
}
