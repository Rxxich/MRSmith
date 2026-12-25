// Package diskfree tells how much room a file system has left.
package diskfree

import "syscall"

// Of returns the bytes free for the panel at path; ok is false when the
// system does not say.
func Of(path string) (free uint64, ok bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return 0, false
	}
	return st.Bavail * uint64(st.Bsize), true
}
