package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"pagehub/internal/storage"
)

// illegal reports a disk state that matches no legal stage of the protocol;
// recovery stops and leaves everything in place for a human (§15.3).
func illegal(op fsOp, what string) error {
	return fmt.Errorf("fs operation %d (%s %q): %s; manual inspection required — data dir left untouched", op.ID, op.Kind, op.Target, what)
}

// recoverOp rolls one unfinished operation back to its "before" state. It is
// re-entrant: every step leaves a state that a later call recognises.
func (s *Service) recoverOp(ctx context.Context, op fsOp) error {
	target := s.siteDir(op.Target)
	old, newp, opd := s.oldDir(op.ID), s.newDir(op.ID), s.opDir(op.ID)
	te, err := exists(target)
	if err != nil {
		return err
	}
	oe, err := exists(old)
	if err != nil {
		return err
	}
	ne, err := exists(newp)
	if err != nil {
		return err
	}
	moveOut := func() error { // target currently holds new content
		if err := os.MkdirAll(opd, 0o700); err != nil {
			return err
		}
		if err := renameSynced(target, newp); err != nil {
			return err
		}
		return s.step("rec-target-out")
	}

	switch op.Kind {
	case "publish":
		if !op.HadOld && oe {
			return illegal(op, "old content in trash for a new publish")
		}
		if op.HadOld {
			switch {
			case oe && te && ne:
				return illegal(op, "old, new and target all present")
			case oe && te:
				if err := moveOut(); err != nil {
					return err
				}
				fallthrough
			case oe:
				if err := renameSynced(old, target); err != nil {
					return err
				}
				if err := s.step("rec-old-back"); err != nil {
					return err
				}
			case te: // old content never moved
			default:
				return illegal(op, "neither old content nor target present")
			}
		} else if te {
			if ne {
				return illegal(op, "new content both staged and at target")
			}
			if err := moveOut(); err != nil {
				return err
			}
		}
		if err := s.removeCreated(op); err != nil {
			return err
		}
	case "delete", "folder_delete":
		if ne {
			return illegal(op, "staged new content for a delete")
		}
		switch {
		case oe && !te:
			if err := renameSynced(old, target); err != nil {
				return err
			}
			if err := s.step("rec-old-back"); err != nil {
				return err
			}
		case !oe && te:
		default:
			return illegal(op, "expected exactly one of trash/old and target")
		}
	case "folder_create":
		if oe || ne {
			return illegal(op, "staged content for a folder creation")
		}
		if err := s.removeCreated(op); err != nil {
			return err
		}
	default:
		return illegal(op, "unknown kind")
	}
	for _, d := range []string{opd, s.trashDir(op.ID)} {
		if err := os.RemoveAll(d); err != nil {
			return err
		}
	}
	if err := s.step("rec-cleanup"); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM fs_operations WHERE id = ?`, op.ID)
	return err
}

// removeCreated removes directories the operation created, deepest first.
// They must be empty: nothing else can write into them under the lock.
func (s *Service) removeCreated(op fsOp) error {
	for i := len(op.Created) - 1; i >= 0; i-- {
		d := s.siteDir(op.Created[i])
		err := os.Remove(d)
		switch {
		case err == nil:
			if err := syncDir(parentDir(d)); err != nil {
				return err
			}
		case os.IsNotExist(err):
		case errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST):
			return illegal(op, "created directory "+op.Created[i]+" is not empty")
		default:
			return err
		}
	}
	return s.step("rec-ancestors")
}

// Recover runs at startup, before any listener opens: it rolls back every
// unfinished operation, then sweeps garbage (§15.3, §15.3.1). An illegal
// state returns an error and the server must not start.
func (s *Service) Recover(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ops, err := s.loadOps(ctx)
	if err != nil {
		return err
	}
	for _, op := range ops {
		s.log.Warn("recovering unfinished operation", "id", op.ID, "kind", op.Kind, "path", op.Target)
		if err := s.recoverOp(ctx, op); err != nil {
			return err
		}
	}
	if err := s.sweepLocked(ctx); err != nil {
		return err
	}
	s.warnStrays(ctx)
	return nil
}

// Sweep removes expired uploads and orphaned operation/trash/tmp directories.
func (s *Service) Sweep(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sweepLocked(ctx)
}

func (s *Service) sweepLocked(ctx context.Context) error {
	ops, err := s.loadOps(ctx)
	if err != nil {
		return err
	}
	live := map[string]bool{}
	for _, op := range ops {
		live[strconv.FormatInt(op.ID, 10)] = true
	}
	for _, d := range []string{storage.OperationsDir, storage.TrashDir} {
		if err := s.removeUnless(d, func(name string) bool { return live[name] }); err != nil {
			return err
		}
	}

	// Uploads: admission, handoff and this scan all hold admitMu, so the
	// listing, the in-flight set and the directory scan are one snapshot.
	s.admitMu.Lock()
	defer s.admitMu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT id, expires_at FROM uploads`)
	if err != nil {
		return err
	}
	active := map[string]bool{}
	var expired []string
	now := s.ms()
	for rows.Next() {
		var id string
		var exp int64
		if err := rows.Scan(&id, &exp); err != nil {
			rows.Close()
			return err
		}
		if exp <= now {
			expired = append(expired, id)
		} else {
			active[id] = true
		}
		if err := s.step("sweep-row"); err != nil {
			rows.Close()
			return err
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err // never act on a partial listing
	}
	if err := s.step("sweep-listed"); err != nil {
		return err
	}
	for id := range s.inflight {
		active[id] = true
	}
	for _, id := range expired {
		if err := os.RemoveAll(s.dir(storage.TmpDir, id)); err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM uploads WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return s.removeUnless(storage.TmpDir, func(name string) bool { return active[name] })
}

func (s *Service) removeUnless(sub string, keep func(string) bool) error {
	ents, err := os.ReadDir(s.dir(sub))
	if err != nil {
		return err
	}
	for _, e := range ents {
		if keep(e.Name()) {
			continue
		}
		if err := os.RemoveAll(s.dir(sub, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// warnStrays logs directories under sites/ that have no node. They are never
// deleted automatically (§15.3.1).
func (s *Service) warnStrays(ctx context.Context) {
	known := map[string]string{}
	rows, err := s.db.QueryContext(ctx, `SELECT path, kind FROM nodes`)
	if err != nil {
		return
	}
	for rows.Next() {
		var p, k string
		if rows.Scan(&p, &k) == nil {
			known[p] = k
		}
	}
	rows.Close()
	sites := s.dir(storage.SitesDir)
	filepath.WalkDir(sites, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == sites {
			return nil
		}
		rel := filepath.ToSlash(strings.TrimPrefix(p, sites+string(os.PathSeparator)))
		kind, ok := known[rel]
		switch {
		case !ok:
			s.log.Warn("unregistered entry under sites/ (left untouched)", "path", rel)
			if d.IsDir() {
				return filepath.SkipDir
			}
		case kind == "page":
			return filepath.SkipDir
		}
		return nil
	})
	for p, k := range known {
		if ok, _ := exists(s.siteDir(p)); !ok {
			s.log.Warn("registered "+k+" has no directory", "path", p)
		}
	}
}
