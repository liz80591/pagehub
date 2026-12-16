package storage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitLayoutCreatesDirs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	if err := InitLayout(root); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"", SitesDir, TmpDir, OperationsDir, TrashDir} {
		fi, err := os.Stat(filepath.Join(root, d))
		if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
			t.Errorf("%q: %v %v", d, fi, err)
		}
	}
	if err := InitLayout(root); err != nil {
		t.Fatal("must be idempotent:", err)
	}
}

func TestInitLayoutTightensPermissions(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, SitesDir), 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(root, 0o755)
	if err := InitLayout(root); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"", SitesDir} {
		fi, _ := os.Stat(filepath.Join(root, d))
		if fi.Mode().Perm() != 0o700 {
			t.Errorf("%q perm %v", d, fi.Mode().Perm())
		}
	}
}

func TestInitLayoutRejectsFileInPlaceOfDir(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, TmpDir), []byte("x"), 0o600)
	if err := InitLayout(root); err == nil {
		t.Fatal("want error when tmp is a file")
	}
}

func TestInitLayoutUnwritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses permissions")
	}
	parent := t.TempDir()
	os.Chmod(parent, 0o500)
	defer os.Chmod(parent, 0o700)
	if err := InitLayout(filepath.Join(parent, "data")); err == nil {
		t.Fatal("want error")
	}
}
