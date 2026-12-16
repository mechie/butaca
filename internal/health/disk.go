package health

import "os"

func fileSize(path string) (uint64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return uint64(fi.Size()), nil // #nosec G115 -- a file's size is never negative
}
