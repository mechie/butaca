package health

import (
	"syscall"
	"testing"
)

func TestAvailable(t *testing.T) {
	t.Parallel()
	// An NFS mount: 1 MiB blocks, counted in 4 KiB fragments.
	if got := available(&syscall.Statfs_t{Bavail: 10, Bsize: 1 << 20, Frsize: 4096}); got != 40960 {
		t.Errorf("fragments: %d", got)
	}
	if got := available(&syscall.Statfs_t{Bavail: 10, Bsize: 4096}); got != 40960 {
		t.Errorf("no fragment size: %d", got)
	}
}
