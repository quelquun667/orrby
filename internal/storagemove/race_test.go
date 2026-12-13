//go:build race

package storagemove

// raceEnabled: the race detector slows every goroutine; the tests wait
// longer for what must happen.
const raceEnabled = true
