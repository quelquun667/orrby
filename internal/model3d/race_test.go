//go:build race

package model3d

// raceEnabled: the race detector allocates for its own bookkeeping.
const raceEnabled = true
