//go:build race

package preview

// raceEnabled: the race detector allocates for its own bookkeeping.
const raceEnabled = true
