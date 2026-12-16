//go:build linux || darwin

package health

import "syscall"

// freeBytes is the space dir's filesystem has free for an unprivileged
// user (the image runs as one).
func freeBytes(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil // #nosec G115 -- a block size is never negative
}
