package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func openTemp(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "pagehub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func migrated(t *testing.T) *DB {
	t.Helper()
	db := openTemp(t)
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestOpenSetsPragmas(t *testing.T) {
	db := openTemp(t)
	for pragma, want := range map[string]string{"foreign_keys": "1", "journal_mode": "wal", "synchronous": "2", "busy_timeout": "5000"} {
		var got string
		if err := db.QueryRow("PRAGMA " + pragma).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s=%s want %s", pragma, got, want)
		}
	}
	if db.Stats().MaxOpenConnections != 1 {
		t.Fatal("MaxOpenConns must be 1")
	}
}

func TestMigrateIdempotentAndCreatesTables(t *testing.T) {
	db := migrated(t)
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal("second migrate:", err)
	}
	for _, tbl := range []string{"users", "nodes", "page_details", "revision_seq", "sessions", "api_tokens", "uploads", "fs_operations", "audit_log", "schema_migrations"} {
		var n int
		db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", tbl).Scan(&n)
		if n != 1 {
			t.Errorf("missing table %s", tbl)
		}
	}
	var v int
	db.QueryRow("SELECT max(version) FROM schema_migrations").Scan(&v)
	if v != SchemaVersion {
		t.Fatalf("schema version %d want %d", v, SchemaVersion)
	}
}

func TestSchemaConstraints(t *testing.T) {
	db := migrated(t)
	if _, err := db.Exec(`INSERT INTO nodes(path,kind,created_at) VALUES('a','bogus',0)`); err == nil {
		t.Error("kind CHECK missing")
	}
	if _, err := db.Exec(`INSERT INTO nodes(path,kind,created_at) VALUES('em','folder',0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO nodes(path,kind,created_at) VALUES('em','page',0)`); err == nil {
		t.Error("path must be unique across kinds")
	}
	if _, err := db.Exec(`INSERT INTO nodes(path,parent_id,kind,created_at) VALUES('x/y',999,'page',0)`); err == nil {
		t.Error("FK not enforced")
	}
	if _, err := db.Exec(`INSERT INTO users(username,display_name,password_hash,role,created_at) VALUES('a','A','h','root',0)`); err == nil {
		t.Error("role CHECK missing")
	}
}

func TestNodeIDAndRevisionNeverReused(t *testing.T) {
	db := migrated(t)
	r1, _ := db.Exec(`INSERT INTO revision_seq DEFAULT VALUES`)
	id1, _ := r1.LastInsertId()
	db.Exec(`DELETE FROM revision_seq`)
	r2, _ := db.Exec(`INSERT INTO revision_seq DEFAULT VALUES`)
	id2, _ := r2.LastInsertId()
	if id2 <= id1 {
		t.Fatalf("revision reused: %d then %d", id1, id2)
	}
	n1, _ := db.Exec(`INSERT INTO nodes(path,kind,created_at) VALUES('p','page',0)`)
	a, _ := n1.LastInsertId()
	db.Exec(`DELETE FROM nodes WHERE id=?`, a)
	n2, _ := db.Exec(`INSERT INTO nodes(path,kind,created_at) VALUES('p','page',0)`)
	b, _ := n2.LastInsertId()
	if b <= a {
		t.Fatalf("node id reused: %d then %d", a, b)
	}
}

func TestMigrateRefusesNewerSchema(t *testing.T) {
	db := migrated(t)
	ctx := context.Background()
	db.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES(99, 0)`)
	var before int
	db.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&before)
	if err := db.Migrate(ctx); !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("got %v", err)
	}
	var after int
	db.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&after)
	if before != after {
		t.Fatal("must not write when refusing")
	}
}

func TestPragmasSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pagehub.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Migrate(context.Background())
	db.Close()
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var fk int
	db.QueryRow("PRAGMA foreign_keys").Scan(&fk)
	if fk != 1 {
		t.Fatal("foreign_keys must be on after reopen")
	}
}
