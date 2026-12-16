-- pagehub schema v1 (design §14.1). Times are UTC Unix milliseconds.

CREATE TABLE users (
  id                   INTEGER PRIMARY KEY AUTOINCREMENT,
  username             TEXT    NOT NULL UNIQUE,
  display_name         TEXT    NOT NULL,
  password_hash        TEXT    NOT NULL,
  role                 TEXT    NOT NULL CHECK (role IN ('admin', 'user')),
  must_change_password INTEGER NOT NULL DEFAULT 1 CHECK (must_change_password IN (0, 1)),
  disabled             INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0, 1)),
  created_at           INTEGER NOT NULL
);

-- Folders and pages share one namespace: path is unique across both kinds.
CREATE TABLE nodes (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  path       TEXT    NOT NULL UNIQUE COLLATE BINARY,
  parent_id  INTEGER REFERENCES nodes(id),
  kind       TEXT    NOT NULL CHECK (kind IN ('folder', 'page')),
  created_by INTEGER REFERENCES users(id),
  created_at INTEGER NOT NULL
);
CREATE INDEX nodes_parent ON nodes(parent_id);

CREATE TABLE page_details (
  node_id    INTEGER PRIMARY KEY REFERENCES nodes(id),
  owner_id   INTEGER NOT NULL REFERENCES users(id),
  title      TEXT    NOT NULL,
  entry      TEXT    NOT NULL,
  size_bytes INTEGER NOT NULL,
  file_count INTEGER NOT NULL,
  revision   INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX page_details_owner ON page_details(owner_id);

-- Global, never-reused revision source (Codex review P1): every publish
-- inserts a row and uses its id as the page's new revision.
CREATE TABLE revision_seq (
  id INTEGER PRIMARY KEY AUTOINCREMENT
);

CREATE TABLE sessions (
  token_hash TEXT    PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id),
  csrf_token TEXT    NOT NULL,
  expires_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX sessions_expires ON sessions(expires_at);
CREATE INDEX sessions_user ON sessions(user_id);

CREATE TABLE api_tokens (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id      INTEGER NOT NULL REFERENCES users(id),
  name         TEXT    NOT NULL,
  token_hash   TEXT    NOT NULL UNIQUE,
  last_used_at INTEGER,
  created_at   INTEGER NOT NULL,
  revoked_at   INTEGER
);
CREATE INDEX api_tokens_user ON api_tokens(user_id);

CREATE TABLE uploads (
  id            TEXT    PRIMARY KEY,
  user_id       INTEGER NOT NULL REFERENCES users(id),
  original_name TEXT    NOT NULL,
  analysis_json TEXT    NOT NULL,
  expires_at    INTEGER NOT NULL,
  created_at    INTEGER NOT NULL
);
CREATE INDEX uploads_expires ON uploads(expires_at);
CREATE INDEX uploads_user ON uploads(user_id);

CREATE TABLE fs_operations (
  id                     INTEGER PRIMARY KEY AUTOINCREMENT,
  kind                   TEXT    NOT NULL CHECK (kind IN ('publish', 'delete', 'folder_create', 'folder_delete')),
  target_path            TEXT    NOT NULL,
  had_old                INTEGER NOT NULL CHECK (had_old IN (0, 1)),
  new_dir                TEXT,
  old_dir                TEXT,
  created_ancestors_json TEXT    NOT NULL DEFAULT '[]',
  created_at             INTEGER NOT NULL
);

CREATE TABLE audit_log (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  occurred_at  INTEGER NOT NULL,
  actor_id     INTEGER REFERENCES users(id),
  source       TEXT    NOT NULL CHECK (source IN ('web', 'api', 'cli')),
  action       TEXT    NOT NULL,
  target       TEXT    NOT NULL DEFAULT '',
  summary_json TEXT    NOT NULL DEFAULT '{}',
  request_id   TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX audit_log_time ON audit_log(occurred_at);
