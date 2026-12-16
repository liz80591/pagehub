package service

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"pagehub/internal/auth"
	"pagehub/internal/domain"
)

// Account is a user as shown to admins and handlers (never the hash).
type Account struct {
	ID          int64       `json:"id"`
	Username    string      `json:"username"`
	DisplayName string      `json:"display_name"`
	Role        domain.Role `json:"role"`
	Disabled    bool        `json:"-"`
	MustChange  bool        `json:"-"`
	PageCount   int         `json:"-"`
	CredVersion int64       `json:"-"` // credential_version when read
	CreatedAt   time.Time   `json:"-"`
}

// Session is a web session.
type Session struct {
	UserID    int64
	CSRF      string
	ExpiresAt time.Time
	Renewed   bool // expiry moved on this request; refresh the cookie
}

// TokenInfo describes an API token (never the token itself).
type TokenInfo struct {
	ID         int64
	Name       string
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

const (
	sessionTTL       = 7 * 24 * time.Hour
	sessionRenewStep = time.Hour
)

var usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

func badRequest(msg string) error { return domain.E(domain.CodeInvalidRequest, msg) }

// ValidateUsername lower-cases and checks a username (§17.2).
func ValidateUsername(u string) (string, error) {
	u = strings.ToLower(strings.TrimSpace(u))
	if !usernameRe.MatchString(u) {
		return "", badRequest("帳號需為 1～32 個小寫英數、- 或 _，且以英數開頭。")
	}
	return u, nil
}

func validateDisplayName(n string) (string, error) {
	n = strings.TrimSpace(n)
	c := utf8.RuneCountInString(n)
	if c < 1 || c > 80 || strings.IndexFunc(n, unicode.IsControl) >= 0 {
		return "", badRequest("顯示名稱需 1～80 個字。")
	}
	return n, nil
}

func passwordErr(p string) error {
	if err := auth.ValidatePassword(p); err != nil {
		return badRequest(err.Error())
	}
	return nil
}

func (s *Service) throttle() *auth.Throttle {
	s.throttleOnce.Do(func() { s.loginThrottle = auth.NewThrottle(5, 5*time.Minute, s.now) })
	return s.loginThrottle
}

func scanAccount(row interface{ Scan(...any) error }) (Account, error) {
	var a Account
	var role string
	var created int64
	err := row.Scan(&a.ID, &a.Username, &a.DisplayName, &role, &a.Disabled, &a.MustChange, &created, &a.CredVersion)
	a.Role = domain.Role(role)
	a.CreatedAt = time.UnixMilli(created).UTC()
	return a, err
}

const accountCols = `id, username, display_name, role, disabled, must_change_password, created_at, credential_version`

func (s *Service) account(ctx context.Context, q querier, id int64) (Account, bool, error) {
	a, err := scanAccount(q.QueryRowContext(ctx, `SELECT `+accountCols+` FROM users WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

// insertUser creates a user row and audits it in tx.
func (s *Service) insertUser(ctx context.Context, tx *sql.Tx, actor domain.Actor, username, display, password string, role domain.Role, mustChange bool) (Account, error) {
	hash, err := auth.HashPassword(password)
	if err != nil {
		return Account{}, internal(err)
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE username = ?`, username).Scan(&n); err != nil {
		return Account{}, internal(err)
	}
	if n > 0 {
		return Account{}, badRequest("這個帳號已經存在。")
	}
	now := s.ms()
	res, err := tx.ExecContext(ctx, `INSERT INTO users(username, display_name, password_hash, role, must_change_password, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		username, display, hash, string(role), mustChange, now)
	if err != nil {
		return Account{}, internal(err)
	}
	id, _ := res.LastInsertId()
	if err := audit(ctx, tx, now, actor, "user_create", username, map[string]any{"user_id": id, "role": role}); err != nil {
		return Account{}, internal(err)
	}
	return Account{ID: id, Username: username, DisplayName: display, Role: role, MustChange: mustChange, CreatedAt: time.UnixMilli(now).UTC()}, nil
}

func (s *Service) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return internal(err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return mapErr(err)
	}
	if err := tx.Commit(); err != nil {
		return internal(err)
	}
	return nil
}

// BootstrapAdmin creates an admin from the CLI with a chosen password.
func (s *Service) BootstrapAdmin(ctx context.Context, username, display, password string) (Account, error) {
	username, err := ValidateUsername(username)
	if err != nil {
		return Account{}, err
	}
	if display, err = validateDisplayName(display); err != nil {
		return Account{}, err
	}
	if err := passwordErr(password); err != nil {
		return Account{}, err
	}
	var acc Account
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var e error
		acc, e = s.insertUser(ctx, tx, domain.Actor{Source: domain.SourceCLI}, username, display, password, domain.RoleAdmin, false)
		return e
	})
	return acc, err
}

// SetPasswordCLI sets a user's password from the CLI (lost admin password),
// revoking sessions and tokens.
func (s *Service) SetPasswordCLI(ctx context.Context, username, password string) error {
	username, err := ValidateUsername(username)
	if err != nil {
		return err
	}
	if err := passwordErr(password); err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return internal(err)
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ?`, username).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return domain.E(domain.CodeNotFound, "找不到這個帳號。")
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ?, must_change_password = 0 WHERE id = ?`, hash, id); err != nil {
			return err
		}
		if err := revokeCredentials(ctx, tx, id, s.ms(), true); err != nil {
			return err
		}
		return audit(ctx, tx, s.ms(), domain.Actor{Source: domain.SourceCLI}, "password_reset", username, map[string]any{"user_id": id})
	})
}

// revokeCredentials ends sessions (and optionally tokens) and bumps the
// credential version, so anything verified against the old credentials can
// no longer be committed.
func revokeCredentials(ctx context.Context, tx *sql.Tx, userID, now int64, tokens bool) error {
	if _, err := tx.ExecContext(ctx, `UPDATE users SET credential_version = credential_version + 1 WHERE id = ?`, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if tokens {
		_, err := tx.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, now, userID)
		return err
	}
	return nil
}

// CreateUser creates an account with a one-time initial password (admin).
func (s *Service) CreateUser(ctx context.Context, a domain.Actor, username, display string, role domain.Role) (Account, string, error) {
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return Account{}, "", err
	}
	if err := requireAdmin(a); err != nil {
		return Account{}, "", err
	}
	if username, err = ValidateUsername(username); err != nil {
		return Account{}, "", err
	}
	if display, err = validateDisplayName(display); err != nil {
		return Account{}, "", err
	}
	if role != domain.RoleAdmin && role != domain.RoleUser {
		return Account{}, "", badRequest("角色不正確。")
	}
	pw := auth.NewInitialPassword()
	var acc Account
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var e error
		acc, e = s.insertUser(ctx, tx, a, username, display, pw, role, true)
		return e
	})
	if err != nil {
		return Account{}, "", err
	}
	return acc, pw, nil
}

func (s *Service) adminTarget(ctx context.Context, a domain.Actor, userID int64) (domain.Actor, Account, error) {
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return a, Account{}, err
	}
	if err := requireAdmin(a); err != nil {
		return a, Account{}, err
	}
	acc, ok, err := s.account(ctx, s.db, userID)
	if err != nil {
		return a, acc, internal(err)
	}
	if !ok {
		return a, acc, domain.E(domain.CodeNotFound, "找不到這個帳號。")
	}
	return a, acc, nil
}

// ResetPassword issues a new one-time password (admin), revoking the user's
// sessions and API tokens.
func (s *Service) ResetPassword(ctx context.Context, a domain.Actor, userID int64) (string, error) {
	a, acc, err := s.adminTarget(ctx, a, userID)
	if err != nil {
		return "", err
	}
	if acc.ID == a.UserID {
		return "", badRequest("要變更自己的密碼，請使用「改密碼」。")
	}
	pw := auth.NewInitialPassword()
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return "", internal(err)
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ?, must_change_password = 1 WHERE id = ?`, hash, acc.ID); err != nil {
			return err
		}
		if err := revokeCredentials(ctx, tx, acc.ID, s.ms(), true); err != nil {
			return err
		}
		return audit(ctx, tx, s.ms(), a, "password_reset", acc.Username, map[string]any{"user_id": acc.ID})
	})
	if err != nil {
		return "", err
	}
	return pw, nil
}

// SetDisabled disables or re-enables an account (admin). Disabling revokes
// all sessions and tokens; re-enabling restores none. Admins cannot disable
// themselves or the last active admin. Holds the content lock so a publish in
// progress re-validates against the final state.
func (s *Service) SetDisabled(ctx context.Context, a domain.Actor, userID int64, disabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, acc, err := s.adminTarget(ctx, a, userID)
	if err != nil {
		return err
	}
	if disabled && acc.ID == a.UserID {
		return badRequest("不能停用自己的帳號。")
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if disabled && acc.Role == domain.RoleAdmin {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE role = 'admin' AND disabled = 0 AND id != ?`, acc.ID).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return badRequest("不能停用最後一個管理者。")
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET disabled = ? WHERE id = ?`, disabled, acc.ID); err != nil {
			return err
		}
		action := "user_enable"
		if disabled {
			action = "user_disable"
			if err := revokeCredentials(ctx, tx, acc.ID, s.ms(), true); err != nil {
				return err
			}
		}
		return audit(ctx, tx, s.ms(), a, action, acc.Username, map[string]any{"user_id": acc.ID})
	})
}

// ChangePassword changes the actor's own password from the web session
// sessionToken and revokes all of their sessions; it returns the updated
// account so the caller can start a fresh session. Allowed while must_change
// is set; then the current password is not asked again. The session and the
// credentials read before hashing are re-checked in the commit transaction.
func (s *Service) ChangePassword(ctx context.Context, a domain.Actor, sessionToken, oldPw, newPw string) (Account, error) {
	var hash string
	acc, err := scanAccountWithHash(s.db.QueryRowContext(ctx, `SELECT `+accountCols+`, password_hash FROM users WHERE id = ?`, a.UserID), &hash)
	if err != nil || acc.Disabled || sessionToken == "" {
		return Account{}, domain.E(domain.CodeUnauthorized, "請重新登入。")
	}
	// A forced change follows a fresh login with the one-time password, so
	// only a voluntary change asks for the current password again.
	if !acc.MustChange && !auth.VerifyPassword(hash, oldPw) {
		return Account{}, badRequest("目前的密碼不正確。")
	}
	if acc.MustChange && auth.VerifyPassword(hash, newPw) {
		return Account{}, badRequest("新密碼不能與目前的密碼相同。")
	}
	if err := passwordErr(newPw); err != nil {
		return Account{}, err
	}
	if !acc.MustChange && oldPw == newPw {
		return Account{}, badRequest("新密碼不能與目前的密碼相同。")
	}
	newHash, err := auth.HashPassword(newPw)
	if err != nil {
		return Account{}, internal(err)
	}
	errStale := domain.E(domain.CodeUnauthorized, "登入狀態已失效（密碼可能已被重設），請重新登入。")
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var live int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sessions s JOIN users u ON u.id = s.user_id
			WHERE s.token_hash = ? AND s.user_id = ? AND s.expires_at > ? AND u.disabled = 0 AND u.credential_version = ?`,
			auth.Hash(sessionToken), a.UserID, s.ms(), acc.CredVersion).Scan(&live); err != nil {
			return err
		}
		if live == 0 {
			return errStale
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ?, must_change_password = 0 WHERE id = ?`, newHash, a.UserID); err != nil {
			return err
		}
		if err := revokeCredentials(ctx, tx, a.UserID, s.ms(), false); err != nil {
			return err
		}
		return audit(ctx, tx, s.ms(), a, "password_change", "", map[string]any{})
	})
	if err != nil {
		return Account{}, err
	}
	acc.MustChange = false
	acc.CredVersion++
	return acc, nil
}

func (s *Service) auditPlain(ctx context.Context, a domain.Actor, action, target string, summary any) {
	err := s.inTx(ctx, func(tx *sql.Tx) error { return audit(ctx, tx, s.ms(), a, action, target, summary) })
	if err != nil {
		s.log.Warn("audit write failed", "action", action, "err", err)
	}
}

var errLogin = domain.E(domain.CodeUnauthorized, "帳號或密碼不正確。")

// Login verifies credentials. The message never reveals whether the account
// exists; 5 consecutive failures lock the username for 5 minutes.
func (s *Service) Login(ctx context.Context, username, password string) (Account, error) {
	key := strings.ToLower(strings.TrimSpace(username))
	if s.throttle().Locked(key) {
		return Account{}, domain.E(domain.CodeRateLimited, "登入失敗次數過多，請 5 分鐘後再試。")
	}
	var hash string
	acc, err := scanAccountWithHash(s.db.QueryRowContext(ctx, `SELECT `+accountCols+`, password_hash FROM users WHERE username = ?`, key), &hash)
	if errors.Is(err, sql.ErrNoRows) {
		auth.DummyVerify(password)
		s.throttle().Fail(key)
		s.auditPlain(ctx, domain.Actor{Source: domain.SourceWeb}, "login_fail", key, map[string]any{"reason": "unknown"})
		return Account{}, errLogin
	}
	if err != nil {
		return Account{}, internal(err)
	}
	if !auth.VerifyPassword(hash, password) || acc.Disabled {
		s.throttle().Fail(key)
		reason := "password"
		if acc.Disabled {
			reason = "disabled"
		}
		s.auditPlain(ctx, domain.Actor{UserID: acc.ID, Source: domain.SourceWeb}, "login_fail", key, map[string]any{"reason": reason})
		return Account{}, errLogin
	}
	s.throttle().Success(key)
	s.auditPlain(ctx, domain.Actor{UserID: acc.ID, Source: domain.SourceWeb}, "login_success", key, map[string]any{})
	return acc, nil
}

func scanAccountWithHash(row *sql.Row, hash *string) (Account, error) {
	var a Account
	var role string
	var created int64
	err := row.Scan(&a.ID, &a.Username, &a.DisplayName, &role, &a.Disabled, &a.MustChange, &created, &a.CredVersion, hash)
	a.Role = domain.Role(role)
	a.CreatedAt = time.UnixMilli(created).UTC()
	return a, err
}

// AdminNames lists active admins' display names for the login page hint.
func (s *Service) AdminNames(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT display_name FROM users WHERE role = 'admin' AND disabled = 0 ORDER BY id`)
	if err != nil {
		return nil, internal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, internal(err)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ListUsers lists accounts with page counts (admin).
func (s *Service) ListUsers(ctx context.Context, a domain.Actor) ([]Account, error) {
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return nil, err
	}
	if err := requireAdmin(a); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+accountCols+`, (SELECT count(*) FROM page_details d WHERE d.owner_id = users.id) FROM users ORDER BY id`)
	if err != nil {
		return nil, internal(err)
	}
	defer rows.Close()
	var out []Account
	for rows.Next() {
		var acc Account
		var role string
		var created int64
		if err := rows.Scan(&acc.ID, &acc.Username, &acc.DisplayName, &role, &acc.Disabled, &acc.MustChange, &created, &acc.CredVersion, &acc.PageCount); err != nil {
			return nil, internal(err)
		}
		acc.Role = domain.Role(role)
		acc.CreatedAt = time.UnixMilli(created).UTC()
		out = append(out, acc)
	}
	return out, rows.Err()
}

// CreateSession starts a web session for acc, as verified by Login or
// ChangePassword. It is refused if the account was disabled or its
// credentials changed since then. Only hashes are stored.
func (s *Service) CreateSession(ctx context.Context, acc Account) (token, csrf string, err error) {
	token, csrf = auth.NewSecret(), auth.NewSecret()
	now := s.now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO sessions(token_hash, user_id, csrf_token, expires_at, created_at)
		SELECT ?, id, ?, ?, ? FROM users WHERE id = ? AND disabled = 0 AND credential_version = ?`,
		auth.Hash(token), csrf, now.Add(sessionTTL).UnixMilli(), now.UnixMilli(), acc.ID, acc.CredVersion)
	if err != nil {
		return "", "", internal(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", "", domain.E(domain.CodeUnauthorized, "帳號狀態已變更，請重新登入。")
	}
	return token, csrf, nil
}

// SessionUser resolves a session token. Sessions slide: at most once an hour
// the expiry moves to now+7 days. Disabled users have no valid session.
func (s *Service) SessionUser(ctx context.Context, token string) (Session, Account, bool, error) {
	if token == "" {
		return Session{}, Account{}, false, nil
	}
	h := auth.Hash(token)
	var sess Session
	var expires int64
	err := s.db.QueryRowContext(ctx, `SELECT user_id, csrf_token, expires_at FROM sessions WHERE token_hash = ?`, h).Scan(&sess.UserID, &sess.CSRF, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return sess, Account{}, false, nil
	}
	if err != nil {
		return sess, Account{}, false, internal(err)
	}
	now := s.now()
	if expires <= now.UnixMilli() {
		s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, h)
		return sess, Account{}, false, nil
	}
	if want := now.Add(sessionTTL).UnixMilli(); want-expires >= sessionRenewStep.Milliseconds() {
		if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET expires_at = ? WHERE token_hash = ?`, want, h); err == nil {
			expires = want
			sess.Renewed = true
		}
	}
	sess.ExpiresAt = time.UnixMilli(expires)
	acc, ok, err := s.account(ctx, s.db, sess.UserID)
	if err != nil {
		return sess, acc, false, internal(err)
	}
	if !ok || acc.Disabled {
		return sess, acc, false, nil
	}
	return sess, acc, true, nil
}

// DeleteSession logs a session out.
func (s *Service) DeleteSession(ctx context.Context, token string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, auth.Hash(token)); err != nil {
		return internal(err)
	}
	return nil
}

// CreateToken issues an API token for the actor; the plaintext is returned
// once and only its hash is stored.
func (s *Service) CreateToken(ctx context.Context, a domain.Actor, name string) (string, TokenInfo, error) {
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return "", TokenInfo{}, err
	}
	name = strings.TrimSpace(name)
	if c := utf8.RuneCountInString(name); c < 1 || c > 60 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", TokenInfo{}, badRequest("token 名稱需 1～60 個字。")
	}
	plain := auth.NewAPIToken()
	now := s.ms()
	var id int64
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO api_tokens(user_id, name, token_hash, created_at) VALUES (?, ?, ?, ?)`, a.UserID, name, auth.Hash(plain), now)
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		return audit(ctx, tx, now, a, "token_create", name, map[string]any{"token_id": id})
	})
	if err != nil {
		return "", TokenInfo{}, err
	}
	return plain, TokenInfo{ID: id, Name: name, CreatedAt: time.UnixMilli(now).UTC()}, nil
}

// ListTokens lists the actor's active tokens.
func (s *Service) ListTokens(ctx context.Context, a domain.Actor) ([]TokenInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, created_at, last_used_at FROM api_tokens WHERE user_id = ? AND revoked_at IS NULL ORDER BY id`, a.UserID)
	if err != nil {
		return nil, internal(err)
	}
	defer rows.Close()
	var out []TokenInfo
	for rows.Next() {
		var t TokenInfo
		var created int64
		var used sql.NullInt64
		if err := rows.Scan(&t.ID, &t.Name, &created, &used); err != nil {
			return nil, internal(err)
		}
		t.CreatedAt = time.UnixMilli(created).UTC()
		if used.Valid {
			u := time.UnixMilli(used.Int64).UTC()
			t.LastUsedAt = &u
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken revokes one of the actor's own tokens.
func (s *Service) RevokeToken(ctx context.Context, a domain.Actor, id int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL`, s.ms(), id, a.UserID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return domain.E(domain.CodeNotFound, "找不到這個 token。")
		}
		return audit(ctx, tx, s.ms(), a, "token_revoke", "", map[string]any{"token_id": id})
	})
}

var errToken = domain.E(domain.CodeUnauthorized, "token 無效、已撤銷，或帳號不可用。")

// AuthenticateToken resolves a bearer token to an API actor. It fails for
// revoked tokens and for disabled or must-change-password accounts.
func (s *Service) AuthenticateToken(ctx context.Context, plain string) (domain.Actor, Account, error) {
	if !strings.HasPrefix(plain, "ph_") {
		return domain.Actor{}, Account{}, errToken
	}
	var id, userID int64
	var used sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT id, user_id, last_used_at FROM api_tokens WHERE token_hash = ? AND revoked_at IS NULL`, auth.Hash(plain)).Scan(&id, &userID, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Actor{}, Account{}, errToken
	}
	if err != nil {
		return domain.Actor{}, Account{}, internal(err)
	}
	acc, ok, err := s.account(ctx, s.db, userID)
	if err != nil {
		return domain.Actor{}, acc, internal(err)
	}
	if !ok || acc.Disabled || acc.MustChange {
		return domain.Actor{}, acc, errToken
	}
	if now := s.ms(); !used.Valid || now-used.Int64 >= time.Minute.Milliseconds() {
		s.db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, now, id)
	}
	return domain.Actor{UserID: acc.ID, Role: acc.Role, Source: domain.SourceAPI}, acc, nil
}
