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
// the driver applies them to every connection it opens. None of them writes
// to the database file. journal_mode=WAL is persistent in the file, so it is
// set by Migrate only after the schema version check passes (an older binary
// must not modify a newer database before refusing it).
var pragmas = []struct{ name, set, want string }{
	{"foreign_keys", "1", "1"},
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
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(p, 0o600); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("chmod %s: %w", p, err)
		}
	}
	q := url.Values{}
	for _, p := range pragmas {
		q.Add("_pragma", p.name+"("+p.set+")")
	}
	// Build a proper file: URI so %, ? and # in directory names are not
	// interpreted as URI syntax by SQLite.
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String()
	sqldb, err := sql.Open("sqlite", dsn)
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
