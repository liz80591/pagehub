//go:build linux || darwin

package storage

import (
	"fmt"
	"syscall"
)

// deviceOf returns the filesystem device id of p; a variable so tests can
// simulate directories on different filesystems.
var deviceOf = func(p string) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(p, &st); err != nil {
		return 0, fmt.Errorf("stat %s: %w", p, err)
	}
	return uint64(st.Dev), nil //nolint:unconvert // Dev is int32 on darwin
}
