//go:build race

package calendar

// raceEnabled: the race detector slows the queries twentyfold or more, so
// the tests that measure a time only log it.
const raceEnabled = true
