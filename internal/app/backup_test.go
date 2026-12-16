package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"pagehub/internal/auth"
	"pagehub/internal/domain"
	"pagehub/internal/service"
	"pagehub/internal/storage"
	"pagehub/internal/store"
)

func seed(t *testing.T, dir string) {
	t.Helper()
	auth.Cost = 4
	ctx := context.Background()
	if err := offline(ctx, dir, func(s *service.Service) error {
		acc, err := s.BootstrapAdmin(ctx, "boss", "老闆", "password-1")
		if err != nil {
			return err
		}
		a := domain.Actor{UserID: acc.ID, Role: domain.RoleAdmin, Source: domain.SourceAPI}
		for _, p := range []string{"em/q4", "hr"} {
			src := service.Source{Parts: partsOf(map[string]string{"index.html": "<title>" + p + "</title>", "img/a.png": "PNG"})}
			if _, err := s.PublishDirect(ctx, a, src, service.PublishCommand{Path: p}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func partsOf(files map[string]string) func() (string, io.Reader, error) {
	var names []string
	for n := range files {
		names = append(names, n)
	}
	i := 0
	return func() (string, io.Reader, error) {
		if i >= len(names) {
			return "", nil, io.EOF
		}
		n := names[i]
		i++
		return n, strings.NewReader(files[n]), nil
	}
}

func TestBackup(t *testing.T) {
	dir := t.TempDir()
	seed(t, dir)
	os.WriteFile(filepath.Join(dir, storage.TmpDir, "junk"), []byte("x"), 0o600)
	dest := filepath.Join(t.TempDir(), "bk")
	m, err := Backup(context.Background(), dir, dest, "v-test")
	if err != nil {
		t.Fatal(err)
	}
	if m.Pages != 2 || m.Files != 4 || m.SchemaVersion != store.SchemaVersion || m.Version != "v-test" {
		t.Fatalf("manifest = %+v", m)
	}
	var onDisk Manifest
	b, _ := os.ReadFile(filepath.Join(dest, "manifest.json"))
	if err := json.Unmarshal(b, &onDisk); err != nil || onDisk.Pages != 2 {
		t.Fatalf("manifest.json: %v %s", err, b)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "sites", "em", "q4", "img", "a.png")); string(got) != "PNG" {
		t.Fatal("site files not copied")
	}
	if _, err := os.Stat(filepath.Join(dest, "tmp")); !os.IsNotExist(err) {
		t.Fatal("tmp backed up")
	}
	st, _ := os.Stat(filepath.Join(dest, "pagehub.db"))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("db mode %v", st.Mode())
	}
	// The snapshot is a working database: restore it into a new data dir.
	restored := t.TempDir()
	os.Rename(filepath.Join(dest, "pagehub.db"), filepath.Join(restored, "pagehub.db"))
	os.Rename(filepath.Join(dest, "sites"), filepath.Join(restored, "sites"))
	err = offline(context.Background(), restored, func(s *service.Service) error {
		acc, err := s.Login(context.Background(), "boss", "password-1")
		if err != nil {
			return err
		}
		pages, err := s.ListMyPages(context.Background(), domain.Actor{UserID: acc.ID, Role: acc.Role, Source: domain.SourceAPI}, 10, 0)
		if err == nil && len(pages) != 2 {
			t.Errorf("restored pages = %d", len(pages))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// Leftovers in the parent: none besides the finished backup.
	ents, _ := os.ReadDir(filepath.Dir(dest))
	if len(ents) != 1 {
		t.Fatalf("parent entries: %v", ents)
	}
}

func TestBackupRefusals(t *testing.T) {
	dir := t.TempDir()
	seed(t, dir)
	ctx := context.Background()
	existing := t.TempDir()
	if _, err := Backup(ctx, dir, existing, "v"); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("existing dest: %v", err)
	}
	if _, err := Backup(ctx, dir, filepath.Join(dir, "bk"), "v"); err == nil || !strings.Contains(err.Error(), "資料目錄") {
		t.Fatalf("dest inside data dir: %v", err)
	}
	// While the service holds the lock, backup refuses.
	lock, err := storage.AcquireLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	dest := filepath.Join(t.TempDir(), "bk")
	if _, err := Backup(ctx, dir, dest, "v"); err == nil || !strings.Contains(err.Error(), "stop the running pagehub") {
		t.Fatalf("locked: %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("partial backup left")
	}
}

var _ = slog.Default
var _ sync.Mutex
