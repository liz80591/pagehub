package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pagehub/internal/service"
	"pagehub/internal/storage"
	"pagehub/internal/store"
)

// Manifest describes a backup directory.
type Manifest struct {
	Format        int       `json:"format"`
	Version       string    `json:"pagehub_version"`
	SchemaVersion int       `json:"schema_version"`
	CreatedAt     time.Time `json:"created_at"`
	Pages         int       `json:"pages"`
	Files         int       `json:"files"`
	Bytes         int64     `json:"bytes"`
}

// Backup makes an offline, consistent backup of dataDir into dest, which
// must not exist yet (§19): it holds the process lock (so the service must
// be stopped), completes recovery first, snapshots the DB with VACUUM INTO,
// copies sites/, writes manifest.json, and only then renames the finished
// directory into place. tmp/, trash/ and operations/ are not backed up.
func Backup(ctx context.Context, dataDir, dest, version string) (Manifest, error) {
	var m Manifest
	dest, err := filepath.Abs(dest)
	if err != nil {
		return m, err
	}
	if _, err := os.Lstat(dest); err == nil {
		return m, fmt.Errorf("備份目的地已存在：%s（請指定新的目錄）", dest)
	}
	if st, err := os.Stat(filepath.Dir(dest)); err != nil || !st.IsDir() {
		return m, fmt.Errorf("備份目的地的上層目錄不存在：%s", filepath.Dir(dest))
	}
	if absData, err := filepath.Abs(dataDir); err == nil {
		if rel, err := filepath.Rel(absData, dest); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return m, errors.New("備份目的地不能放在資料目錄裡")
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "pagehub.db")); err != nil {
		return m, fmt.Errorf("資料目錄 %s 裡沒有 pagehub 資料庫（路徑打錯了？）", dataDir)
	}
	err = offlineDB(ctx, dataDir, func(db *store.DB, svc *service.Service) error {
		if err := svc.Recover(ctx); err != nil {
			return fmt.Errorf("復原未完成的操作：%w", err)
		}
		b := make([]byte, 6)
		rand.Read(b)
		tmp := dest + ".partial-" + hex.EncodeToString(b)
		if err := os.Mkdir(tmp, 0o700); err != nil {
			return err
		}
		ok := false
		defer func() {
			if !ok {
				os.RemoveAll(tmp)
			}
		}()
		if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, filepath.Join(tmp, "pagehub.db")); err != nil {
			return fmt.Errorf("資料庫快照：%w", err)
		}
		if err := os.Chmod(filepath.Join(tmp, "pagehub.db"), 0o600); err != nil {
			return err
		}
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM page_details`).Scan(&m.Pages); err != nil {
			return err
		}
		if err := db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&m.SchemaVersion); err != nil {
			return err
		}
		files, bytes, dirs, err := copyTree(filepath.Join(dataDir, storage.SitesDir), filepath.Join(tmp, storage.SitesDir))
		if err != nil {
			return fmt.Errorf("複製 sites：%w", err)
		}
		for i := len(dirs) - 1; i >= 0; i-- { // deepest first, so every entry is durable
			if err := syncPath(dirs[i]); err != nil {
				return err
			}
		}
		m.Format, m.Version, m.CreatedAt, m.Files, m.Bytes = 1, version, time.Now().UTC(), files, bytes
		mj, _ := json.MarshalIndent(m, "", "  ")
		if err := writeSynced(filepath.Join(tmp, "manifest.json"), mj); err != nil {
			return err
		}
		if err := syncPath(tmp); err != nil {
			return err
		}
		if err := os.Rename(tmp, dest); err != nil {
			return err
		}
		ok = true
		return syncPath(filepath.Dir(dest))
	})
	return m, err
}

func copyTree(src, dst string) (files int, total int64, dirs []string, err error) {
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			dirs = append(dirs, target)
			return os.MkdirAll(target, 0o700)
		case d.Type().IsRegular():
			n, err := copyFile(p, target)
			files++
			total += n
			return err
		default:
			return fmt.Errorf("sites 裡有非一般檔案：%s", rel)
		}
	})
	return files, total, dirs, err
}

func copyFile(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}

func writeSynced(p string, b []byte) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func syncPath(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
