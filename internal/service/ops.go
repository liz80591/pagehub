package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"

	"pagehub/internal/domain"
	"pagehub/internal/storage"
)

// fsOp is a persisted filesystem operation (§15). While its row exists the
// business transaction has not committed and recovery rolls the disk back.
type fsOp struct {
	ID      int64
	Kind    string // publish | delete | folder_create | folder_delete
	Target  string // logical path
	HadOld  bool
	Created []string // directories this operation created, shortest first
}

func (s *Service) opDir(id int64) string {
	return s.dir(storage.OperationsDir, strconv.FormatInt(id, 10))
}
func (s *Service) trashDir(id int64) string {
	return s.dir(storage.TrashDir, strconv.FormatInt(id, 10))
}
func (s *Service) newDir(id int64) string { return s.opDir(id) + "/new" }
func (s *Service) oldDir(id int64) string { return s.trashDir(id) + "/old" }

// insertOp persists the operation in one transaction. It reports started
// when the row may exist (so the caller must roll back or recover it).
func (s *Service) insertOp(ctx context.Context, op *fsOp) (started bool, err error) {
	created, _ := json.Marshal(op.Created)
	if op.Created == nil {
		created = []byte("[]")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO fs_operations(kind, target_path, had_old, created_ancestors_json, created_at) VALUES (?, ?, ?, ?, ?)`,
		op.Kind, op.Target, op.HadOld, string(created), s.ms())
	if err != nil {
		return false, err
	}
	if op.ID, err = res.LastInsertId(); err != nil {
		return false, err
	}
	if err := s.step("op-insert"); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fs_operations SET new_dir = ?, old_dir = ? WHERE id = ?`,
		fmt.Sprintf("%s/%d/new", storage.OperationsDir, op.ID), fmt.Sprintf("%s/%d/old", storage.TrashDir, op.ID), op.ID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		var n int
		if qerr := s.db.QueryRowContext(ctx, `SELECT count(*) FROM fs_operations WHERE id = ?`, op.ID).Scan(&n); qerr != nil || n != 0 {
			return true, err
		}
		return false, err
	}
	return true, nil
}

func (s *Service) loadOps(ctx context.Context) ([]fsOp, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, target_path, had_old, created_ancestors_json FROM fs_operations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ops []fsOp
	for rows.Next() {
		var op fsOp
		var created string
		if err := rows.Scan(&op.ID, &op.Kind, &op.Target, &op.HadOld, &created); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(created), &op.Created); err != nil {
			return nil, fmt.Errorf("fs operation %d: bad created list: %w", op.ID, err)
		}
		ops = append(ops, op)
	}
	return ops, rows.Err()
}

type undecidableError struct{ err error }

func (e undecidableError) Error() string { return "commit outcome unknown: " + e.err.Error() }

// runOp executes the §15 protocol: persist the operation, change the disk,
// then one transaction that applies the business change and deletes the
// operation row. Failure before commit rolls the disk back; a failed
// rollback or an undecidable commit marks the service broken.
//
// The caller holds s.mu. Once started, the protocol runs to completion even if
// the request is cancelled: a half-finished operation is worse than a slow one.
func (s *Service) runOp(ctx context.Context, op *fsOp, fsSteps func(op *fsOp) error, dbSteps func(ctx context.Context, tx *sql.Tx) error) error {
	ctx = context.WithoutCancel(ctx)
	if err := s.writable(); err != nil {
		return err
	}
	fail := func(err error) error {
		if errors.Is(err, errCrash) {
			return err
		}
		if rerr := s.recoverOp(ctx, *op); rerr != nil {
			s.fatal(fmt.Errorf("rollback of operation %d failed: %w (after: %v)", op.ID, rerr, err))
			return internal(err)
		}
		return mapErr(err)
	}
	if started, err := s.insertOp(ctx, op); err != nil {
		if started {
			return fail(err)
		}
		return mapErr(err)
	}
	if err := s.step("op-row"); err != nil {
		return fail(err)
	}
	if err := fsSteps(op); err != nil {
		return fail(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	if err := dbSteps(ctx, tx); err != nil {
		tx.Rollback()
		return fail(err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM fs_operations WHERE id = ?`, op.ID); err != nil {
		tx.Rollback()
		return fail(err)
	}
	if err := s.step("commit"); err != nil {
		tx.Rollback()
		return fail(err)
	}
	err = tx.Commit()
	if herr := s.step("commit-result"); err == nil && herr != nil {
		err = herr // simulates a lost acknowledgement of a commit that happened
	}
	if err != nil {
		tx.Rollback()
		var n int
		if qerr := s.db.QueryRowContext(ctx, `SELECT count(*) FROM fs_operations WHERE id = ?`, op.ID).Scan(&n); qerr != nil {
			s.fatal(undecidableError{err})
			return internal(err)
		}
		if n != 0 {
			return fail(err)
		}
		// The row is gone: the transaction did commit.
	}
	if err := s.step("after-commit"); errors.Is(err, errCrash) {
		return err
	}
	for _, d := range []string{s.trashDir(op.ID), s.opDir(op.ID)} {
		if err := os.RemoveAll(d); err != nil {
			s.log.Warn("cleanup after commit failed; sweeper will retry", "dir", d, "err", err)
		}
	}
	return nil
}

func mapErr(err error) error {
	var ae *domain.AppError
	if errors.As(err, &ae) {
		return err
	}
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return &domain.AppError{Code: domain.CodeStorageUnavailable, Message: "伺服器磁碟空間不足，請通知管理者。", Err: err}
	}
	return internal(err)
}

// mkdirSynced creates dir (0700) and syncs its parent.
func mkdirSynced(p string) error {
	if err := os.Mkdir(p, 0o700); err != nil {
		return err
	}
	return syncDir(parentDir(p))
}

func renameSynced(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	if err := syncDir(parentDir(from)); err != nil {
		return err
	}
	return syncDir(parentDir(to))
}

func parentDir(p string) string {
	for i := len(p) - 1; i > 0; i-- {
		if p[i] == '/' || p[i] == os.PathSeparator {
			return p[:i]
		}
	}
	return "."
}
