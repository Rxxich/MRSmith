//go:build !linux

package agent

// The agent runs on Linux; elsewhere it only builds, for tests.
func diskUsage(string) (total, used uint64) { return 0, 0 }
