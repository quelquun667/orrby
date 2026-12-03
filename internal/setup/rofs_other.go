//go:build !linux

package setup

// readOnlyFS is only known on Linux.
func readOnlyFS(string) bool { return false }
