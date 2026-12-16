package storage

import (
	"fmt"
	"os"
	"path/filepath"
)

// Subdirectories of the data directory (design §6.5, §15.1). All must live on
// the same filesystem so renames between them are atomic.
const (
	SitesDir      = "sites"
	TmpDir        = "tmp"
	OperationsDir = "operations"
	TrashDir      = "trash"
)

// InitLayout creates the data directory and its subdirectories with mode
// 0700, tightening permissions on existing ones, and verifies it can write.
func InitLayout(dataDir string) error {
	for _, d := range []string{"", SitesDir, TmpDir, OperationsDir, TrashDir} {
		p := filepath.Join(dataDir, d)
		if err := os.MkdirAll(p, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", p, err)
		}
		fi, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("stat %s: %w", p, err)
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s exists but is not a directory", p)
		}
		if fi.Mode().Perm() != 0o700 {
			if err := os.Chmod(p, 0o700); err != nil {
				return fmt.Errorf("chmod %s: %w", p, err)
			}
		}
	}
	probe, err := os.CreateTemp(filepath.Join(dataDir, TmpDir), ".write-probe-*")
	if err != nil {
		return fmt.Errorf("data directory %s is not writable: %w", dataDir, err)
	}
	probe.Close()
	return os.Remove(probe.Name())
}
