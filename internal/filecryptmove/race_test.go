//go:build race

package filecryptmove

// raceEnabled: the race detector slows every goroutine; the tests wait
// longer under it.
const raceEnabled = true
