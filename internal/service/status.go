package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"pagehub/internal/content"
	"pagehub/internal/domain"
)

// nodeInfo is a namespace node, with page details when Kind is page.
type nodeInfo struct {
	ID        int64
	Path      string
	Kind      string
	OwnerID   int64
	OwnerName string
	Revision  int64
	Entry     string
	Title     string
}

func getNode(ctx context.Context, q querier, path string) (nodeInfo, bool, error) {
	var n nodeInfo
	var owner sql.NullInt64
	var ownerName, entry, title sql.NullString
	var rev sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT n.id, n.path, n.kind, d.owner_id, u.display_name, d.revision, d.entry, d.title
		FROM nodes n LEFT JOIN page_details d ON d.node_id = n.id LEFT JOIN users u ON u.id = d.owner_id
		WHERE n.path = ?`, path).Scan(&n.ID, &n.Path, &n.Kind, &owner, &ownerName, &rev, &entry, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return n, false, nil
	}
	if err != nil {
		return n, false, err
	}
	n.OwnerID, n.OwnerName, n.Revision, n.Entry, n.Title = owner.Int64, ownerName.String, rev.Int64, entry.String, title.String
	return n, true, nil
}

func getNodeByID(ctx context.Context, q querier, id int64) (nodeInfo, bool, error) {
	var path string
	err := q.QueryRowContext(ctx, `SELECT path FROM nodes WHERE id = ?`, id).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return nodeInfo{}, false, nil
	}
	if err != nil {
		return nodeInfo{}, false, err
	}
	return getNode(ctx, q, path)
}

// ancestors returns the proper prefixes of a valid path, shortest first.
func ancestors(path string) []string {
	segs := strings.Split(path, "/")
	out := make([]string, 0, len(segs)-1)
	for i := 1; i < len(segs); i++ {
		out = append(out, strings.Join(segs[:i], "/"))
	}
	return out
}

// pathState is the full evaluation of a target path for actor a (§6.2).
type pathState struct {
	check   domain.PathCheck
	node    nodeInfo // valid when status is mine/taken/admin_override/folder
	missing []string // ancestors that do not exist yet (to be created)
}

var statusMessages = map[domain.PathStatus]string{
	domain.PathFree:          "這個路徑可以使用。",
	domain.PathMine:          "這是你的頁面，發佈將完整覆蓋內容。",
	domain.PathTaken:         "這個路徑已被其他人使用，請換一個名稱。",
	domain.PathAdminOverride: "這是其他人的頁面；你可以管理者身分覆蓋，擁有者不變。",
	domain.PathFolder:        "這個路徑是資料夾，不能放頁面。",
	domain.PathUnderPage:     "這個路徑位於某個頁面底下，頁面不能再放東西。",
}

func (s *Service) evalPath(ctx context.Context, q querier, a domain.Actor, raw string) (pathState, error) {
	p, err := content.ValidatePagePath(raw)
	if err != nil {
		var ae *domain.AppError
		errors.As(err, &ae)
		return pathState{check: domain.PathCheck{Path: raw, Status: domain.PathInvalid, Message: ae.Message}}, nil
	}
	st := pathState{check: domain.PathCheck{Path: p, URL: s.cfg.ViewURL(p)}}
	set := func(status domain.PathStatus) {
		st.check.Status = status
		st.check.Message = statusMessages[status]
	}
	for _, anc := range ancestors(p) {
		n, ok, err := getNode(ctx, q, anc)
		if err != nil {
			return st, err
		}
		if !ok {
			st.missing = append(st.missing, anc)
			continue
		}
		if n.Kind == "page" {
			set(domain.PathUnderPage)
			return st, nil
		}
	}
	n, ok, err := getNode(ctx, q, p)
	if err != nil {
		return st, err
	}
	switch {
	case !ok:
		set(domain.PathFree)
		return st, nil
	case n.Kind == "folder":
		set(domain.PathFolder)
	case n.OwnerID == a.UserID:
		set(domain.PathMine)
	case a.Role == domain.RoleAdmin:
		set(domain.PathAdminOverride)
	default:
		set(domain.PathTaken)
	}
	st.node = n
	if n.Kind == "page" {
		rev := n.Revision
		st.check.Owner = &domain.Owner{ID: n.OwnerID, DisplayName: n.OwnerName}
		st.check.Revision = &rev
	}
	return st, nil
}

// CheckPath previews what publishing to path would do. It is advisory only;
// writes re-evaluate under the lock.
func (s *Service) CheckPath(ctx context.Context, a domain.Actor, path string) (domain.PathCheck, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return domain.PathCheck{}, err
	}
	st, err := s.evalPath(ctx, s.db, a, path)
	if err != nil {
		return domain.PathCheck{}, internal(err)
	}
	return st.check, nil
}
