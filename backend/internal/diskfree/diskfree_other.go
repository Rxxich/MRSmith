//go:build !linux

// Package diskfree tells how much room a file system has left.
package diskfree

// Of returns the bytes free for the panel at path; ok is false when the
// system does not say.
func Of(string) (free uint64, ok bool) { return 0, false }
