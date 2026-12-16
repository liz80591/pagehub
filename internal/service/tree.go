package service

import (
	"context"
	"sort"
	"strings"
	"time"

	"pagehub/internal/content"
	"pagehub/internal/domain"
)

// TreeNode is one folder or page in the directory tree (§8.4, §8.6).
type TreeNode struct {
	ID    int64  `json:"id"`
	Path  string `json:"path"`
	Name  string `json:"name"`
	Depth int    `json:"depth"`
	Kind  string `json:"kind"` // "folder" or "page"

	// Folders.
	CreatorName string `json:"creator_name,omitempty"`
	Pages       int    `json:"pages"` // pages anywhere below
	Empty       bool   `json:"empty"` // no children at all

	// Pages. Title, size, revision, URL and update time are only filled for
	// the owner and admins; others see that the path is taken and by whom.
	OwnerName     string    `json:"owner_name,omitempty"`
	OwnerDisabled bool      `json:"owner_disabled,omitempty"`
	Mine          bool      `json:"mine"`
	Title         string    `json:"title,omitempty"`
	SizeBytes     int64     `json:"size_bytes,omitempty"`
	Revision      int64     `json:"revision,omitempty"`
	URL           string    `json:"url,omitempty"`
	UpdatedAt     time.Time `json:"updated_at,omitzero"`
}

// Tree lists every folder and page, depth-first in path-segment order.
func (s *Service) Tree(ctx context.Context, a domain.Actor) ([]TreeNode, error) {
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT n.id, n.path, n.kind, COALESCE(c.display_name, ''),
		       COALESCE(d.owner_id, 0), COALESCE(o.display_name, ''), COALESCE(o.disabled, 0),
		       COALESCE(d.title, ''), COALESCE(d.size_bytes, 0), COALESCE(d.revision, 0), COALESCE(d.updated_at, 0)
		FROM nodes n
		LEFT JOIN users c ON c.id = n.created_by
		LEFT JOIN page_details d ON d.node_id = n.id
		LEFT JOIN users o ON o.id = d.owner_id`)
	if err != nil {
		return nil, internal(err)
	}
	defer rows.Close()
	var out []TreeNode
	for rows.Next() {
		var n TreeNode
		var ownerID, updated int64
		var disabled int
		if err := rows.Scan(&n.ID, &n.Path, &n.Kind, &n.CreatorName, &ownerID, &n.OwnerName, &disabled,
			&n.Title, &n.SizeBytes, &n.Revision, &updated); err != nil {
			return nil, internal(err)
		}
		segs := strings.Split(n.Path, "/")
		n.Name, n.Depth = segs[len(segs)-1], len(segs)-1
		if n.Kind == "page" {
			n.CreatorName = ""
			n.OwnerDisabled = disabled == 1
			n.Mine = ownerID == a.UserID
			if n.Mine || a.Role == domain.RoleAdmin {
				n.URL = s.cfg.ViewURL(n.Path)
				n.UpdatedAt = time.UnixMilli(updated)
			} else {
				n.Title, n.SizeBytes, n.Revision, n.OwnerDisabled = "", 0, 0, false
			}
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, internal(err)
	}
	sort.Slice(out, func(i, j int) bool { return segLess(out[i].Path, out[j].Path) })
	// Children follow their folder in this order, so walk back up a stack
	// to count descendants.
	var stack []int
	for i := range out {
		for len(stack) > 0 && !strings.HasPrefix(out[i].Path, out[stack[len(stack)-1]].Path+"/") {
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 {
			out[stack[len(stack)-1]].Empty = false
		}
		if out[i].Kind == "page" {
			for _, f := range stack {
				out[f].Pages++
			}
		} else {
			out[i].Empty = true
			stack = append(stack, i)
		}
	}
	return out, nil
}

// segLess orders paths segment by segment, so "em/x" sorts before "em-2".
func segLess(a, b string) bool {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] != bs[i] {
			return as[i] < bs[i]
		}
	}
	return len(as) < len(bs)
}

// PageByPath returns a page for its owner or an admin.
func (s *Service) PageByPath(ctx context.Context, a domain.Actor, path string) (PageInfo, error) {
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return PageInfo{}, err
	}
	notFound := domain.E(domain.CodeNotFound, "找不到這個頁面。")
	if _, err := content.ValidatePagePath(path); err != nil {
		return PageInfo{}, notFound
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+pageCols+` WHERE n.path = ?`, path)
	if err != nil {
		return PageInfo{}, internal(err)
	}
	pages, err := s.scanPages(rows)
	if err != nil {
		return PageInfo{}, internal(err)
	}
	if len(pages) == 0 {
		return PageInfo{}, notFound
	}
	p := pages[0]
	if p.OwnerID != a.UserID && a.Role != domain.RoleAdmin {
		return PageInfo{}, domain.E(domain.CodeForbidden, "只有擁有者或管理者可以查看。")
	}
	return p, nil
}
