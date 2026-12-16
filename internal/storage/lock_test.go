//go:build linux || darwin

package storage

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestHelperHoldLock runs only as a child process: it takes the lock and
// holds it so the parent can observe contention from a separate process.
func TestHelperHoldLock(t *testing.T) {
	if os.Getenv("PAGEHUB_LOCK_HELPER") == "" {
		t.Skip("helper process only")
	}
	l, err := AcquireLock(os.Getenv("PAGEHUB_LOCK_DIR"))
	if err != nil {
		os.Exit(3)
	}
	fmt.Println("locked")
	os.Stdout.Sync()
	time.Sleep(10 * time.Second)
	l.Release()
}

func startHolder(t *testing.T, dir string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldLock$")
	cmd.Env = append(os.Environ(), "PAGEHUB_LOCK_HELPER=1", "PAGEHUB_LOCK_DIR="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || line != "locked\n" {
		t.Fatalf("helper did not lock: %q %v", line, err)
	}
	return cmd
}

func TestAcquireLockFailsWhenHeldByOtherProcess(t *testing.T) {
	dir := t.TempDir()
	startHolder(t, dir)
	if _, err := AcquireLock(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("want ErrLocked, got %v", err)
	}
}

func TestAcquireLockSucceedsWithStaleFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pagehub.lock"), []byte("old pid 123"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := AcquireLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestLockReleasedWhenHolderKilled(t *testing.T) {
	dir := t.TempDir()
	cmd := startHolder(t, dir)
	cmd.Process.Kill()
	cmd.Wait()
	l, err := AcquireLock(dir)
	if err != nil {
		t.Fatalf("lock must be free after holder died: %v", err)
	}
	l.Release()
}

func TestAcquireLockTightensExistingFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, LockFile)
	os.WriteFile(p, nil, 0o644)
	l, err := AcquireLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	l.Release()
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("perm %v", fi.Mode().Perm())
	}
}
