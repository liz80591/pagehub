// Package storetest provides migrated databases and fixtures for tests.
package storetest

import (
	"context"
	"path/filepath"
	"testing"

	"pagehub/internal/store"
)

// New opens a migrated database in a temp dir.
func New(t testing.TB) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "pagehub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return db
}

// AddUser inserts a user and returns its id.
func AddUser(t testing.TB, db *store.DB, username, role string) int64 {
	t.Helper()
	res, err := db.Exec(`INSERT INTO users(username, display_name, password_hash, role, must_change_password, created_at)
		VALUES (?, ?, 'x', ?, 0, 0)`, username, username+"-name", role)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// AddNode inserts a folder or page node (no page_details) and returns its id.
func AddNode(t testing.TB, db *store.DB, path, kind string, parent *int64, by int64) int64 {
	t.Helper()
	res, err := db.Exec(`INSERT INTO nodes(path, parent_id, kind, created_by, created_at) VALUES (?, ?, ?, ?, 0)`, path, parent, kind, by)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// AddPage inserts a page node with details at the given revision.
func AddPage(t testing.TB, db *store.DB, path string, parent *int64, owner int64, entry string, revision int64) int64 {
	t.Helper()
	id := AddNode(t, db, path, "page", parent, owner)
	if _, err := db.Exec(`INSERT INTO page_details(node_id, owner_id, title, entry, size_bytes, file_count, revision, updated_at)
		VALUES (?, ?, ?, ?, 0, 0, ?, 0)`, id, owner, path, entry, revision); err != nil {
		t.Fatal(err)
	}
	return id
}
