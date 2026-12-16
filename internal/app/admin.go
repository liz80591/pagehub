package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"pagehub/internal/service"
	"pagehub/internal/storage"
	"pagehub/internal/store"
)

// offline opens the data directory for a CLI command while holding the
// process lock, so it never races a running server (§14.2).
func offline(ctx context.Context, dataDir string, fn func(*service.Service) error) error {
	return offlineDB(ctx, dataDir, func(_ *store.DB, s *service.Service) error { return fn(s) })
}

// offlineDB is offline with the database handle too.
func offlineDB(ctx context.Context, dataDir string, fn func(*store.DB, *service.Service) error) error {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	lock, err := storage.AcquireLock(dataDir)
	if err != nil {
		return fmt.Errorf("%w (stop the running pagehub first)", err)
	}
	defer lock.Release()
	if err := storage.InitLayout(dataDir); err != nil {
		return err
	}
	db, err := store.Open(filepath.Join(dataDir, "pagehub.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		return err
	}
	svc := service.New(service.Config{DB: db, DataDir: dataDir, Mu: &sync.RWMutex{},
		ViewURL: func(p string) string { return "/" + p + "/" }, // offline: no public host
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil))})
	return fn(db, svc)
}

// CreateAdmin creates an administrator from the command line (§5: the first
// admin is created this way; the password is chosen by the operator).
func CreateAdmin(ctx context.Context, dataDir, username, display, password string) error {
	return offline(ctx, dataDir, func(s *service.Service) error {
		_, err := s.BootstrapAdmin(ctx, username, display, password)
		return err
	})
}

// SetPassword resets any account's password from the command line, for when
// the last administrator forgot theirs.
func SetPassword(ctx context.Context, dataDir, username, password string) error {
	return offline(ctx, dataDir, func(s *service.Service) error {
		return s.SetPasswordCLI(ctx, username, password)
	})
}
