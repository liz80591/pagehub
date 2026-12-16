// Package store owns the SQLite database: connection setup, migrations and
// (later) queries.
package store

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"

	_ "modernc.org/sqlite" // pure-Go driver, registers "sqlite"
)

// DB wraps the single-connection SQLite handle.
type DB struct{ *sql.DB }

// Connection-level settings (design §14.2). Passed as _pragma DSN params so
// the driver applies them to every connection it opens.
var pragmas = []struct{ name, set, want string }{
	{"foreign_keys", "1", "1"},
	{"journal_mode", "WAL", "wal"},
	{"synchronous", "FULL", "2"},
	{"busy_timeout", "5000", "5000"},
}

// Open opens (creating if needed) the database at path with one connection
// and verifies every required PRAGMA took effect.
func Open(path string) (*DB, error) {
	// Create (or tighten) the file as 0600 before SQLite touches it; SQLite
	// gives the -wal/-shm files the same permissions as the database file.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open database file: %w", err)
	}
	f.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, fmt.Errorf("chmod database file: %w", err)
	}
	q := url.Values{}
	for _, p := range pragmas {
		q.Add("_pragma", p.name+"("+p.set+")")
	}
	sqldb, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	sqldb.SetMaxOpenConns(1)
	for _, p := range pragmas {
		var got string
		if err := sqldb.QueryRow("PRAGMA " + p.name).Scan(&got); err != nil {
			sqldb.Close()
			return nil, fmt.Errorf("read PRAGMA %s: %w", p.name, err)
		}
		if !strings.EqualFold(got, p.want) {
			sqldb.Close()
			return nil, fmt.Errorf("PRAGMA %s is %q, want %q", p.name, got, p.want)
		}
	}
	return &DB{sqldb}, nil
}
