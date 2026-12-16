//go:build linux || darwin

package content

import "syscall"

// freeBytes reports space available to unprivileged users on p's filesystem.
var freeBytes = func(p string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(p, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
