//go:build race

package api

// raceEnabled: the race detector slows SQLite tenfold or more.
const raceEnabled = true
