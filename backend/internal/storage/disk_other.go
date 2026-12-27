//go:build !linux

package storage

// freeBytes is only known on the server's system.
func freeBytes(string) (uint64, bool) { return 0, false }
