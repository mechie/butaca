//go:build !linux && !darwin

package health

func freeBytes(string) (uint64, error) { return 0, errNoStatfs }
