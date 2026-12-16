package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// PageRef is what the view port needs to serve a page.
type PageRef struct {
	NodeID   int64
	Path     string
	Entry    string
	Revision int64
}

// LongestPage returns the page whose path is the longest of prefixes.
func (db *DB) LongestPage(ctx context.Context, prefixes []string) (PageRef, bool, error) {
	if len(prefixes) == 0 {
		return PageRef{}, false, nil
	}
	args := make([]any, len(prefixes))
	for i, p := range prefixes {
		args[i] = p
	}
	q := `SELECT n.id, n.path, d.entry, d.revision FROM nodes n JOIN page_details d ON d.node_id = n.id
		WHERE n.kind = 'page' AND n.path IN (?` + strings.Repeat(",?", len(prefixes)-1) + `)
		ORDER BY length(n.path) DESC LIMIT 1`
	var p PageRef
	err := db.QueryRowContext(ctx, q, args...).Scan(&p.NodeID, &p.Path, &p.Entry, &p.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return PageRef{}, false, nil
	}
	if err != nil {
		return PageRef{}, false, err
	}
	return p, true, nil
}
