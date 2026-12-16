package service

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path"
	"time"

	"pagehub/internal/content"
	"pagehub/internal/domain"
	"pagehub/internal/storage"
)

// PublishCommand is the input of Publish / PublishDirect (§18.2, §18.3).
type PublishCommand struct {
	UploadID         string // two-step web flow only
	Path             string
	Entry            string
	Overwrite        bool
	ExpectedRevision *int64
}

func conflict(code domain.ErrorCode, st pathState, msg string) error {
	e := domain.E(code, msg)
	e.Status = st.check.Status
	e.Path = st.check.Path
	return e
}

// validateTarget applies §6.2 and the overwrite/revision rules of §18.3.
func validateTarget(st pathState, cmd PublishCommand) error {
	switch st.check.Status {
	case domain.PathInvalid:
		return domain.E(domain.CodeInvalidPath, st.check.Message)
	case domain.PathFolder, domain.PathUnderPage, domain.PathTaken:
		return conflict(domain.CodePathConflict, st, st.check.Message)
	case domain.PathMine, domain.PathAdminOverride:
		if !cmd.Overwrite {
			return conflict(domain.CodeOverwriteRequired, st, "這個路徑已有頁面，需明確同意覆蓋（overwrite=true）。")
		}
		if cmd.ExpectedRevision != nil && *cmd.ExpectedRevision != st.node.Revision {
			return conflict(domain.CodeRevisionConflict, st, "頁面在你確認後已被更新，請重新確認。")
		}
	case domain.PathFree:
		if cmd.ExpectedRevision != nil {
			return conflict(domain.CodeRevisionConflict, st, "原頁面已被刪除，請重新確認。")
		}
	}
	return nil
}

// Publish publishes a prepared upload (two-step web flow).
func (s *Service) Publish(ctx context.Context, a domain.Actor, cmd PublishCommand) (domain.PublishResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return domain.PublishResult{}, err
	}
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return domain.PublishResult{}, err
	}
	prep, err := s.loadUpload(ctx, s.db, a, cmd.UploadID)
	if err != nil {
		return domain.PublishResult{}, err
	}
	return s.commitPublish(ctx, a, s.dir(storage.TmpDir, cmd.UploadID), prep, cmd)
}

// PublishDirect uploads and publishes in one call (API, §10.2). Content is
// prepared outside the lock; a failed preview or entry choice leaves nothing.
func (s *Service) PublishDirect(ctx context.Context, a domain.Actor, src Source, cmd PublishCommand) (domain.PublishResult, error) {
	if err := s.writable(); err != nil {
		return domain.PublishResult{}, err
	}
	s.mu.RLock()
	a, _, err := s.authorize(ctx, s.db, a)
	var st pathState
	if err == nil {
		if st, err = s.evalPath(ctx, s.db, a, cmd.Path); err != nil {
			err = internal(err)
		}
	}
	s.mu.RUnlock()
	if err != nil {
		return domain.PublishResult{}, err
	}
	if err := validateTarget(st, cmd); err != nil {
		return domain.PublishResult{}, err
	}
	ad, err := s.reserve(ctx, a, false)
	if err != nil {
		return domain.PublishResult{}, err
	}
	defer ad.release()
	dst := s.dir(storage.TmpDir, ad.id)
	defer os.RemoveAll(dst) // no-op once moved into sites/
	prep, err := s.prepare(dst, src)
	if err != nil {
		return domain.PublishResult{}, mapPrepareErr(err)
	}
	if _, _, err := prep.ChooseEntry(cmd.Entry); err != nil {
		return domain.PublishResult{}, err
	}
	if err := s.step("direct-prepared"); err != nil {
		return domain.PublishResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cmd.UploadID = ""
	return s.commitPublish(ctx, a, dst, prep, cmd)
}

// commitPublish runs §15.2 steps 2–6. The caller holds s.mu; the actor is
// re-validated here, under the lock, whatever the caller checked earlier.
func (s *Service) commitPublish(ctx context.Context, a domain.Actor, src string, prep *content.Prepared, cmd PublishCommand) (domain.PublishResult, error) {
	start := time.Now()
	defer func() { s.log.Debug("publish lock held", "ms", time.Since(start).Milliseconds()) }()
	if err := s.writable(); err != nil {
		return domain.PublishResult{}, err
	}
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return domain.PublishResult{}, err
	}

	st, err := s.evalPath(ctx, s.db, a, cmd.Path)
	if err != nil {
		return domain.PublishResult{}, internal(err)
	}
	if err := validateTarget(st, cmd); err != nil {
		return domain.PublishResult{}, err
	}
	entry, title, err := prep.ChooseEntry(cmd.Entry)
	if err != nil {
		return domain.PublishResult{}, err
	}
	p := st.check.Path
	if title == "" {
		title = path.Base(p)
	}
	hadOld := st.node.Kind == "page"
	target := s.siteDir(p)
	// Directories without nodes must not be merged into or adopted.
	strays := st.missing
	if !hadOld {
		strays = append(append([]string{}, st.missing...), p)
	}
	for _, d := range strays {
		if ok, err := exists(s.siteDir(d)); err != nil || ok {
			s.log.Warn("unregistered directory blocks publish", "path", d)
			return domain.PublishResult{}, internal(fmt.Errorf("unregistered directory at %s", d))
		}
	}

	op := &fsOp{Kind: "publish", Target: p, HadOld: hadOld, Created: st.missing}
	var rev int64
	err = s.runOp(ctx, op, func(op *fsOp) error {
		if err := mkdirSynced(s.opDir(op.ID)); err != nil {
			return err
		}
		if err := renameSynced(src, s.newDir(op.ID)); err != nil {
			return err
		}
		if err := s.step("move-new"); err != nil {
			return err
		}
		for _, anc := range st.missing {
			if err := mkdirSynced(s.siteDir(anc)); err != nil {
				return err
			}
		}
		if err := s.step("mkdir-ancestors"); err != nil {
			return err
		}
		if hadOld {
			if err := mkdirSynced(s.trashDir(op.ID)); err != nil {
				return err
			}
			if err := renameSynced(target, s.oldDir(op.ID)); err != nil {
				return err
			}
			if err := s.step("move-old"); err != nil {
				return err
			}
		}
		if err := renameSynced(s.newDir(op.ID), target); err != nil {
			return err
		}
		return s.step("move-target")
	}, func(ctx context.Context, tx *sql.Tx) error {
		now := s.ms()
		if err := insertFolders(ctx, tx, st.missing, a.UserID, now); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO revision_seq DEFAULT VALUES`)
		if err != nil {
			return err
		}
		if rev, err = res.LastInsertId(); err != nil {
			return err
		}
		action := "publish"
		if hadOld {
			action = "overwrite"
			_, err = tx.ExecContext(ctx, `UPDATE page_details SET title=?, entry=?, size_bytes=?, file_count=?, revision=?, updated_at=? WHERE node_id=?`,
				title, entry, prep.SizeBytes, prep.FileCount, rev, now, st.node.ID)
		} else {
			var nodeID int64
			if nodeID, err = insertNode(ctx, tx, p, "page", a.UserID, now); err == nil {
				_, err = tx.ExecContext(ctx, `INSERT INTO page_details(node_id, owner_id, title, entry, size_bytes, file_count, revision, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
					nodeID, a.UserID, title, entry, prep.SizeBytes, prep.FileCount, rev, now)
			}
		}
		if err != nil {
			return err
		}
		if cmd.UploadID != "" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM uploads WHERE id = ?`, cmd.UploadID); err != nil {
				return err
			}
		}
		return audit(ctx, tx, now, a, action, p, map[string]any{
			"revision": rev, "entry": entry, "size_bytes": prep.SizeBytes, "file_count": prep.FileCount,
			"owner_id": st.check.Owner,
		})
	})
	if err != nil {
		return domain.PublishResult{}, err
	}
	outcome := domain.ResultCreated
	if hadOld {
		outcome = domain.ResultOverwritten
	}
	return domain.PublishResult{Path: p, URL: s.cfg.ViewURL(p), Title: title, Entry: entry, Result: outcome, Revision: rev}, nil
}

// insertNode inserts a node whose parent (if any) already exists in tx.
func insertNode(ctx context.Context, tx *sql.Tx, p, kind string, by, now int64) (int64, error) {
	var parent any
	if dir := path.Dir(p); dir != "." {
		var pid int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM nodes WHERE path = ? AND kind = 'folder'`, dir).Scan(&pid); err != nil {
			return 0, fmt.Errorf("parent of %s: %w", p, err)
		}
		parent = pid
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO nodes(path, parent_id, kind, created_by, created_at) VALUES (?, ?, ?, ?, ?)`, p, parent, kind, by, now)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func insertFolders(ctx context.Context, tx *sql.Tx, paths []string, by, now int64) error {
	for _, f := range paths {
		if _, err := insertNode(ctx, tx, f, "folder", by, now); err != nil {
			return err
		}
	}
	return nil
}
