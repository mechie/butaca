package health

import "syscall"

// freeBytes is the space dir's filesystem has free for an unprivileged
// user (the image runs as one).
func freeBytes(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return available(&st), nil
}

// available counts free blocks in the fragment size, which NFS and CIFS
// report smaller than the block size; a filesystem that leaves it 0 uses
// the block size.
func available(st *syscall.Statfs_t) uint64 {
	unit := st.Frsize
	if unit == 0 {
		unit = st.Bsize
	}
	return uint64(st.Bavail) * uint64(unit) // #nosec G115 -- a block size is never negative
}
