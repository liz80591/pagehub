//go:build linux || darwin

// Package storage holds on-disk concerns: the process lock, data directory
// layout and (later) file operations and recovery.
package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ErrLocked means another pagehub process holds the data directory lock.
var ErrLocked = errors.New("data directory is in use by another pagehub process")

// LockFile is the lock file name inside the data directory.
const LockFile = "pagehub.lock"

// Lock is an OS exclusive lock on <data-dir>/pagehub.lock. Whether it is held
// is decided by the OS (flock), never by the file's existence, so a file left
// behind by a crashed process does not block startup.
type Lock struct{ f *os.File }

// AcquireLock takes the lock without blocking.
func AcquireLock(dataDir string) (*Lock, error) {
	f, err := os.OpenFile(filepath.Join(dataDir, LockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return nil, fmt.Errorf("chmod lock file: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	return &Lock{f: f}, nil
}

// Release unlocks and closes the lock file. The file itself is kept.
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	err := syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	if cerr := l.f.Close(); err == nil {
		err = cerr
	}
	l.f = nil
	return err
}
