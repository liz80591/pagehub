// Package service holds pagehub's business rules (design §13, §15, §18.1).
// Web and API handlers call it with an Actor; it never sees http.Request.
package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"pagehub/internal/auth"
	"pagehub/internal/content"
	"pagehub/internal/domain"
	"pagehub/internal/storage"
	"pagehub/internal/store"
)

// Config wires a Service.
type Config struct {
	DB      *store.DB
	DataDir string
	Mu      *sync.RWMutex // global content lock shared with the view port
	ViewURL func(path string) string
	Now     func() time.Time
	Logger  *slog.Logger
	Limits  content.Limits
	// OnFatal is called when the disk and DB may disagree and only a restart
	// (startup recovery) can repair them; serve shuts down.
	OnFatal func(error)

	UploadTTL      time.Duration // default 1h
	MaxUserUploads int           // default 3
	MaxTmpBytes    int64         // default 2 GiB
	MaxAnalyses    int           // default 2
	MaxReceives    int           // concurrent request bodies being received; default 4
}

// Service implements the business operations.
type Service struct {
	cfg    Config
	db     *store.DB
	mu     *sync.RWMutex
	log    *slog.Logger
	now    func() time.Time
	sem    chan struct{}
	recv   chan struct{} // receive slots (spools)
	broken atomic.Bool

	// admitMu guards inflight, upload admission/handoff and the sweeper's tmp
	// scan (Codex M1b review).
	admitMu  sync.Mutex
	inflight map[string]inflight // tmp dirs being prepared, keyed by id

	hook func(step string) error // fault injection (tests)

	throttleOnce  sync.Once
	loginThrottle *auth.Throttle
}

type inflight struct {
	user int64
	size int64
}

// New returns a Service with defaults filled in.
func New(c Config) *Service {
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	if c.Limits == (content.Limits{}) {
		c.Limits = content.DefaultLimits()
	}
	if c.UploadTTL == 0 {
		c.UploadTTL = time.Hour
	}
	if c.MaxUserUploads == 0 {
		c.MaxUserUploads = 3
	}
	if c.MaxTmpBytes == 0 {
		c.MaxTmpBytes = 2 << 30
	}
	if c.MaxReceives == 0 {
		c.MaxReceives = 4
	}
	if c.MaxAnalyses == 0 {
		c.MaxAnalyses = 2
	}
	if c.OnFatal == nil {
		c.OnFatal = func(error) {}
	}
	return &Service{
		cfg: c, db: c.DB, mu: c.Mu, log: c.Logger, now: c.Now,
		sem: make(chan struct{}, c.MaxAnalyses), recv: make(chan struct{}, c.MaxReceives), inflight: map[string]inflight{},
	}
}

func (s *Service) dir(parts ...string) string {
	return filepath.Join(append([]string{s.cfg.DataDir}, parts...)...)
}

func (s *Service) siteDir(path string) string {
	return s.dir(storage.SitesDir, filepath.FromSlash(path))
}

func (s *Service) ms() int64 { return s.now().UnixMilli() }

// step runs a fault-injection hook point.
func (s *Service) step(name string) error {
	if s.hook != nil {
		return s.hook(name)
	}
	return nil
}

// errCrash simulates the process dying at a hook point: no in-process
// rollback runs, leaving state for Recover (tests only).
var errCrash = errors.New("simulated crash")

func internal(err error) error {
	return &domain.AppError{Code: domain.CodeInternal, Message: "伺服器內部錯誤。", Err: err}
}

// user is the authoritative account state, re-read inside the lock.
type user struct {
	ID          int64
	DisplayName string
	Role        domain.Role
	Disabled    bool
	MustChange  bool
}

type querier interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

func loadUser(ctx context.Context, q querier, id int64) (user, bool, error) {
	var u user
	var role string
	err := q.QueryRowContext(ctx, `SELECT id, display_name, role, disabled, must_change_password FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.DisplayName, &role, &u.Disabled, &u.MustChange)
	if errors.Is(err, sql.ErrNoRows) {
		return u, false, nil
	}
	u.Role = domain.Role(role)
	return u, err == nil, err
}

// authorize re-validates the actor against the DB and returns the effective
// actor (role from the DB, not the caller's copy).
func (s *Service) authorize(ctx context.Context, q querier, a domain.Actor) (domain.Actor, user, error) {
	u, ok, err := loadUser(ctx, q, a.UserID)
	if err != nil {
		return a, u, internal(err)
	}
	if !ok || u.Disabled {
		return a, u, domain.E(domain.CodeUnauthorized, "帳號不存在或已停用。")
	}
	if u.MustChange && a.Source != domain.SourceCLI {
		return a, u, domain.E(domain.CodeForbidden, "請先設定新密碼。")
	}
	a.Role = u.Role
	return a, u, nil
}

func requireAdmin(a domain.Actor) error {
	if a.Role != domain.RoleAdmin {
		return domain.E(domain.CodeForbidden, "只有管理者可以執行這個操作。")
	}
	return nil
}

// writable refuses content changes after an unrecoverable inconsistency.
func (s *Service) writable() error {
	if s.broken.Load() {
		return domain.E(domain.CodeStorageUnavailable, "服務需要重新啟動以修復資料，暫停寫入。")
	}
	return nil
}

func (s *Service) fatal(err error) {
	if s.broken.CompareAndSwap(false, true) {
		s.log.Error("content store inconsistent; refusing writes until restart", "err", err)
		s.cfg.OnFatal(err)
	}
}

func audit(ctx context.Context, tx *sql.Tx, now int64, a domain.Actor, action, target string, summary any) error {
	b, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	var actor any
	if a.UserID != 0 {
		actor = a.UserID
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(occurred_at, actor_id, source, action, target, summary_json) VALUES (?, ?, ?, ?, ?, ?)`,
		now, actor, string(a.Source), action, target, string(b))
	return err
}

// syncDir fsyncs a directory so renames inside it are durable.
func syncDir(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync %s: %w", p, err)
	}
	return nil
}

func exists(p string) (bool, error) {
	_, err := os.Lstat(p)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

// Broken reports that the content store may be inconsistent; the view port
// must stop serving content and writes are refused until restart.
func (s *Service) Broken() bool { return s.broken.Load() }

// SetNowForTest replaces the clock (tests in other packages).
func (s *Service) SetNowForTest(f func() time.Time) { s.now = f; s.cfg.Now = f }
