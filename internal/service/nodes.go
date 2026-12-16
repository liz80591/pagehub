package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"pagehub/internal/domain"
)

// Folder is a created folder.
type Folder struct {
	ID   int64  `json:"id"`
	Path string `json:"path"`
}

// PreviewPage is a page that a folder deletion would remove.
type PreviewPage struct {
	ID        int64
	Path      string
	Title     string
	OwnerName string
}

// DeletePreview lists a folder subtree for the confirmation dialog (§6.1, §15.4).
type DeletePreview struct {
	FolderID    int64
	Path        string
	Folders     int // sub-folders, excluding the folder itself
	Pages       []PreviewPage
	Fingerprint string
}

// TransferCommand moves page ownership: listed pages, or all of FromUserID's.
type TransferCommand struct {
	PageIDs    []int64
	FromUserID int64
	ToUserID   int64
}

// PageInfo describes a page for listings.
type PageInfo struct {
	ID        int64     `json:"id"`
	Path      string    `json:"path"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Entry     string    `json:"entry"`
	Revision  int64     `json:"revision"`
	SizeBytes int64     `json:"size_bytes"`
	FileCount int       `json:"file_count"`
	UpdatedAt time.Time `json:"updated_at"`
	OwnerID   int64     `json:"-"`
	OwnerName string    `json:"-"`
}

// subtreeWhere matches a path and everything under it without LIKE, whose
// "_" wildcard would match path characters.
const subtreeWhere = `(n.path = ? OR substr(n.path, 1, length(?) + 1) = ? || '/')`

func subtreeArgs(p string) []any { return []any{p, p, p} }

// removeSubtree moves a page or folder directory to trash and deletes its
// nodes in one operation (§15.4).
func (s *Service) removeSubtree(ctx context.Context, a domain.Actor, n nodeInfo, kind, action string, summary any) error {
	op := &fsOp{Kind: kind, Target: n.Path, HadOld: true}
	target := s.siteDir(n.Path)
	return s.runOp(ctx, op, func(op *fsOp) error {
		if err := mkdirSynced(s.trashDir(op.ID)); err != nil {
			return err
		}
		if err := renameSynced(target, s.oldDir(op.ID)); err != nil {
			return err
		}
		return s.step("move-old")
	}, func(ctx context.Context, tx *sql.Tx) error {
		args := subtreeArgs(n.Path)
		if _, err := tx.ExecContext(ctx, `DELETE FROM page_details WHERE node_id IN (SELECT n.id FROM nodes n WHERE `+subtreeWhere+`)`, args...); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT n.id FROM nodes n WHERE `+subtreeWhere+` ORDER BY length(n.path) DESC`, args...)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		for _, id := range ids { // children before parents (parent_id FK)
			if _, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id); err != nil {
				return err
			}
		}
		return audit(ctx, tx, s.ms(), a, action, n.Path, summary)
	})
}

// DeletePage deletes a page (owner or admin). expectedRevision, when given,
// must match the current revision.
func (s *Service) DeletePage(ctx context.Context, a domain.Actor, pageID int64, expectedRevision *int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return err
	}
	n, ok, err := getNodeByID(ctx, s.db, pageID)
	if err != nil {
		return internal(err)
	}
	if !ok || n.Kind != "page" {
		return domain.E(domain.CodeNotFound, "找不到這個頁面。")
	}
	if n.OwnerID != a.UserID && a.Role != domain.RoleAdmin {
		return domain.E(domain.CodeForbidden, "只有擁有者或管理者可以刪除這個頁面。")
	}
	if expectedRevision != nil && *expectedRevision != n.Revision {
		return domain.E(domain.CodeRevisionConflict, "頁面在你確認後已被更新，請重新整理後再刪除。")
	}
	return s.removeSubtree(ctx, a, n, "delete", "delete", map[string]any{"owner_id": n.OwnerID, "revision": n.Revision, "title": n.Title})
}

// CreateFolder creates an (empty) folder and any missing ancestors.
func (s *Service) CreateFolder(ctx context.Context, a domain.Actor, path string) (Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return Folder{}, err
	}
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return Folder{}, err
	}
	st, err := s.evalPath(ctx, s.db, a, path)
	if err != nil {
		return Folder{}, internal(err)
	}
	switch st.check.Status {
	case domain.PathFree:
	case domain.PathInvalid:
		return Folder{}, domain.E(domain.CodeInvalidPath, st.check.Message)
	case domain.PathFolder:
		return Folder{}, conflict(domain.CodePathConflict, st, "這個資料夾已經存在。")
	case domain.PathUnderPage:
		return Folder{}, conflict(domain.CodePathConflict, st, st.check.Message)
	default:
		return Folder{}, conflict(domain.CodePathConflict, st, "這個路徑已有頁面。")
	}
	p := st.check.Path
	created := append(append([]string{}, st.missing...), p)
	for _, d := range created {
		if ok, err := exists(s.siteDir(d)); err != nil || ok {
			return Folder{}, internal(fmt.Errorf("unregistered directory at %s", d))
		}
	}
	var id int64
	op := &fsOp{Kind: "folder_create", Target: p, Created: created}
	err = s.runOp(ctx, op, func(*fsOp) error {
		for _, d := range created {
			if err := mkdirSynced(s.siteDir(d)); err != nil {
				return err
			}
		}
		return s.step("mkdir-ancestors")
	}, func(ctx context.Context, tx *sql.Tx) error {
		now := s.ms()
		if err := insertFolders(ctx, tx, st.missing, a.UserID, now); err != nil {
			return err
		}
		var err error
		if id, err = insertNode(ctx, tx, p, "folder", a.UserID, now); err != nil {
			return err
		}
		return audit(ctx, tx, now, a, "folder_create", p, map[string]any{"created": created})
	})
	if err != nil {
		return Folder{}, err
	}
	return Folder{ID: id, Path: p}, nil
}

func (s *Service) preview(ctx context.Context, q querier, folder nodeInfo) (DeletePreview, error) {
	rows, err := q.QueryContext(ctx, `SELECT n.id, n.path, n.kind, COALESCE(d.revision, 0), COALESCE(d.owner_id, 0), COALESCE(d.title, ''), COALESCE(u.display_name, '')
		FROM nodes n LEFT JOIN page_details d ON d.node_id = n.id LEFT JOIN users u ON u.id = d.owner_id
		WHERE `+subtreeWhere+` ORDER BY n.path`, subtreeArgs(folder.Path)...)
	if err != nil {
		return DeletePreview{}, err
	}
	defer rows.Close()
	pv := DeletePreview{FolderID: folder.ID, Path: folder.Path}
	var lines []string
	for rows.Next() {
		var id, rev, owner int64
		var p, kind, title, ownerName string
		if err := rows.Scan(&id, &p, &kind, &rev, &owner, &title, &ownerName); err != nil {
			return pv, err
		}
		lines = append(lines, fmt.Sprintf("%d|%s|%s|%d|%d", id, p, kind, rev, owner))
		switch {
		case kind == "page":
			pv.Pages = append(pv.Pages, PreviewPage{ID: id, Path: p, Title: title, OwnerName: ownerName})
		case id != folder.ID:
			pv.Folders++
		}
	}
	if err := rows.Err(); err != nil {
		return pv, err
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	pv.Fingerprint = hex.EncodeToString(sum[:])
	return pv, nil
}

func (s *Service) adminFolder(ctx context.Context, q querier, a domain.Actor, nodeID int64) (domain.Actor, nodeInfo, error) {
	a, _, err := s.authorize(ctx, q, a)
	if err != nil {
		return a, nodeInfo{}, err
	}
	if err := requireAdmin(a); err != nil {
		return a, nodeInfo{}, err
	}
	n, ok, err := getNodeByID(ctx, q, nodeID)
	if err != nil {
		return a, n, internal(err)
	}
	if !ok || n.Kind != "folder" {
		return a, n, domain.E(domain.CodeNotFound, "找不到這個資料夾。")
	}
	return a, n, nil
}

// PreviewDeleteFolder lists what deleting a folder would remove (admin).
func (s *Service) PreviewDeleteFolder(ctx context.Context, a domain.Actor, nodeID int64) (DeletePreview, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, n, err := s.adminFolder(ctx, s.db, a, nodeID)
	if err != nil {
		return DeletePreview{}, err
	}
	pv, err := s.preview(ctx, s.db, n)
	if err != nil {
		return pv, internal(err)
	}
	return pv, nil
}

// DeleteFolder deletes a folder and its whole subtree (admin). The subtree
// must still match the confirmed preview's fingerprint.
func (s *Service) DeleteFolder(ctx context.Context, a domain.Actor, nodeID int64, fingerprint string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	a, n, err := s.adminFolder(ctx, s.db, a, nodeID)
	if err != nil {
		return err
	}
	pv, err := s.preview(ctx, s.db, n)
	if err != nil {
		return internal(err)
	}
	if pv.Fingerprint != fingerprint {
		return domain.E(domain.CodeRevisionConflict, "資料夾內容在你確認後有變動，請重新確認要刪除的項目。")
	}
	paths := make([]string, len(pv.Pages))
	for i, p := range pv.Pages {
		paths[i] = p.Path
	}
	return s.removeSubtree(ctx, a, n, "folder_delete", "folder_delete", map[string]any{"pages": paths, "folders": pv.Folders})
}

// TransferPages changes page owners (admin); the new owner must be active.
func (s *Service) TransferPages(ctx context.Context, a domain.Actor, cmd TransferCommand) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(); err != nil {
		return err
	}
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return err
	}
	if err := requireAdmin(a); err != nil {
		return err
	}
	to, ok, err := loadUser(ctx, s.db, cmd.ToUserID)
	if err != nil {
		return internal(err)
	}
	if !ok || to.Disabled {
		return domain.E(domain.CodeInvalidRequest, "目標帳號不存在或已停用。")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return internal(err)
	}
	defer tx.Rollback()
	var moved int64
	if len(cmd.PageIDs) > 0 {
		for _, id := range cmd.PageIDs {
			res, err := tx.ExecContext(ctx, `UPDATE page_details SET owner_id = ? WHERE node_id = ?`, to.ID, id)
			if err != nil {
				return internal(err)
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return domain.E(domain.CodeNotFound, "找不到要轉移的頁面。")
			}
			moved++
		}
	} else {
		res, err := tx.ExecContext(ctx, `UPDATE page_details SET owner_id = ? WHERE owner_id = ?`, to.ID, cmd.FromUserID)
		if err != nil {
			return internal(err)
		}
		moved, _ = res.RowsAffected()
	}
	if err := audit(ctx, tx, s.ms(), a, "page_transfer", fmt.Sprint(cmd.ToUserID), map[string]any{
		"page_ids": cmd.PageIDs, "from_user_id": cmd.FromUserID, "to_user_id": to.ID, "count": moved,
	}); err != nil {
		return internal(err)
	}
	if err := tx.Commit(); err != nil {
		return internal(err)
	}
	return nil
}

func (s *Service) scanPages(rows *sql.Rows) ([]PageInfo, error) {
	defer rows.Close()
	var out []PageInfo
	for rows.Next() {
		var p PageInfo
		var updated int64
		if err := rows.Scan(&p.ID, &p.Path, &p.Title, &p.Entry, &p.Revision, &p.SizeBytes, &p.FileCount, &updated, &p.OwnerID, &p.OwnerName); err != nil {
			return nil, err
		}
		p.URL = s.cfg.ViewURL(p.Path)
		p.UpdatedAt = time.UnixMilli(updated).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

const pageCols = `n.id, n.path, d.title, d.entry, d.revision, d.size_bytes, d.file_count, d.updated_at, d.owner_id, u.display_name
	FROM nodes n JOIN page_details d ON d.node_id = n.id JOIN users u ON u.id = d.owner_id`

// ListMyPages lists the actor's pages by id, after afterID (cursor).
// limit defaults to 50 and is capped at 200.
func (s *Service) ListMyPages(ctx context.Context, a domain.Actor, limit int, afterID int64) ([]PageInfo, error) {
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	rows, err := s.db.QueryContext(ctx, `SELECT `+pageCols+` WHERE d.owner_id = ? AND n.id > ? ORDER BY n.id LIMIT ?`, a.UserID, afterID, limit)
	if err != nil {
		return nil, internal(err)
	}
	pages, err := s.scanPages(rows)
	if err != nil {
		return nil, internal(err)
	}
	return pages, nil
}
