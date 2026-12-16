-- Bumped on every password change/reset and on disable, so a login or a
-- password change that was verified against older credentials cannot be
-- committed afterwards (Codex M2 review P1).
ALTER TABLE users ADD COLUMN credential_version INTEGER NOT NULL DEFAULT 0;
