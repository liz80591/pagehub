# pagehub M0 基礎與契約 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 建出可啟動的 pagehub 骨架：CLI `serve`、設定與位址偵測、程序鎖、資料目錄、SQLite（含全部 v1 schema）、domain 型別與錯誤碼、雙 HTTP listener 組裝。

**Architecture:** 單一 Go binary；`cmd/pagehub` 只做 CLI 與組裝，`internal/app.Run` 依序「取得程序鎖 → 建資料目錄 → 開 DB 並 migrate →（M1b 會插入復原）→ 同時綁定兩個 listener → 服務 → 收到 ctx 取消後優雅關閉」。M0 的兩個 handler 只是佔位，真正路由在 M1a／M2。

**Tech Stack:** Go 1.24（`go.mod` 寫 `go 1.24`）、標準庫 `net/http`／`log/slog`／`embed`／`flag`、`modernc.org/sqlite`（純 Go）、`syscall.Flock`。

**Spec:** `docs/design.md`（需求以 §1–11【已定】為準；實作依 §12–19、§21）

## Global Constraints

- `go.mod`：`go 1.24`；依賴必須能在 Go 1.24.6 build，不得拉入要求更高 Go 版本的套件（§13）。
- 只用標準庫路由；純 Go SQLite（`modernc.org/sqlite`），不得需要 cgo（§4.1、§13）。
- 部署 OS：Linux、macOS；build matrix 至少 linux/amd64、linux/arm64、darwin/amd64、darwin/arm64（§21.3）。
- 預設 `--view-addr :8765`、`--admin-addr :8766`；`--data-dir` 預設 Linux `/srv/pagehub`、macOS `/usr/local/var/pagehub`，不使用工作目錄（§5、§6.5）。
- 資料目錄 0700、檔案 0600；`sites`、`tmp`、`operations`、`trash` 同一檔案系統（§15.1）。
- SQLite：`MaxOpenConns(1)`；`foreign_keys=ON`、`journal_mode=WAL`、`synchronous=FULL`、`busy_timeout=5000`，設定後要讀回驗證（§14.2）。
- 時間存 UTC Unix milliseconds（§14.1）。
- 任一 listener 啟動失敗，整個 serve 結束，不能只開一半（§19）。
- `serve`、`admin create`、`backup` 都要先取得 `<data-dir>/pagehub.lock` 的 OS 排他鎖；以 OS 鎖判斷，不以檔案存在判斷（§14.2）。
- 較舊 binary 遇到較新 schema 拒絕啟動（§14.2）。
- log 不得包含 Authorization、Cookie、密碼、token（§17.2）。

## Review Focus

1. **資料目錄不存在或不可寫**：應在開任何 listener 前以清楚錯誤結束（Task 7 `TestRunFailsBeforeListeningWhenDataDirUnwritable`）。
2. **`--public-host` 帶 scheme、port 或 path**（如 `http://10.0.0.8`、`10.0.0.8:8765`、`host/x`）：拒絕並說明只接受 host/IP（Task 2 `TestParseRejectsBadPublicHost`）。
3. **上次程序 crash 留下的鎖檔**：檔案存在但無人持鎖時必須能取得（Task 4 `TestAcquireLockSucceedsWithStaleFile`）。
4. **`--view-addr` 與 `--admin-addr` 設成同一 port**：啟動前報錯（Task 2 `TestParseRejectsSameAddr`）。
5. **資料庫由較新版本建立**：拒絕啟動且不修改 DB（Task 6 `TestMigrateRefusesNewerSchema`）。

---

## File Structure

```text
go.mod / go.sum
cmd/pagehub/main.go               CLI 子命令、exit code、signal
internal/domain/actor.go          Role、Source、Actor
internal/domain/path.go           PathStatus 常數
internal/domain/errors.go         ErrorCode、AppError、HTTPStatus 對照
internal/config/config.go         Config、Parse、DefaultDataDir、驗證
internal/config/detect.go         IPv4 偵測、HostResolver（30 秒快取）
internal/storage/lock.go          AcquireLock（flock）
internal/storage/layout.go        InitLayout
internal/store/store.go           Open、PRAGMA 驗證
internal/store/migrate.go         Migrate、ErrSchemaTooNew
internal/store/migrations/0001_init.sql
internal/httpview/handler.go      M0 佔位 handler
internal/httpadmin/handler.go     M0 佔位 handler
internal/app/app.go               Run：組裝與生命週期
```

---

### Task 1: Module 與 domain 型別、錯誤碼

**Files:**
- Create: `go.mod`, `internal/domain/actor.go`, `internal/domain/path.go`, `internal/domain/errors.go`
- Test: `internal/domain/errors_test.go`

**Interfaces:**
- Produces:
  - `type Role string`（`RoleAdmin = "admin"`、`RoleUser = "user"`）；`type Source string`（`SourceWeb = "web"`、`SourceAPI = "api"`、`SourceCLI = "cli"`）
  - `type Actor struct { UserID int64; Role Role; Source Source }`
  - `type PathStatus string`：`free`、`mine`、`taken`、`admin_override`、`folder`、`under_page`、`invalid`（§10.2）
  - `type ErrorCode string`，常數涵蓋 §18.3 表格全部 code：`invalid_path`、`invalid_request`、`unsafe_archive`、`unauthorized`、`forbidden`、`csrf_failed`、`not_found`、`path_conflict`、`overwrite_required`、`revision_conflict`、`upload_expired`、`upload_too_large`、`expanded_limit_exceeded`、`entry_required`、`invalid_entry`、`no_html`、`rate_limited`、`upload_quota_exceeded`、`storage_unavailable`、`server_busy`、`internal_error`
  - `type AppError struct { Code ErrorCode; Message string; Status PathStatus; Path string; Candidates []Candidate; Err error }`，實作 `Error()`、`Unwrap()`
  - `type Candidate struct { Path string \`json:"path"\`; Title string \`json:"title"\` }`
  - `func (c ErrorCode) HTTPStatus() int`
  - `func E(code ErrorCode, msg string) *AppError`

- [ ] **Step 1: `go mod init pagehub`，把 `go` 指令改成 `go 1.24`**

- [ ] **Step 2: Write the failing test**

```go
func TestErrorCodeHTTPStatus(t *testing.T) {
    cases := map[ErrorCode]int{
        CodeInvalidPath: 400, CodeInvalidRequest: 400, CodeUnsafeArchive: 400,
        CodeUnauthorized: 401, CodeForbidden: 403, CodeCSRFFailed: 403,
        CodeNotFound: 404, CodePathConflict: 409, CodeOverwriteRequired: 409,
        CodeRevisionConflict: 409, CodeUploadExpired: 410, CodeUploadTooLarge: 413,
        CodeExpandedLimitExceeded: 413, CodeEntryRequired: 422, CodeInvalidEntry: 422,
        CodeNoHTML: 422, CodeRateLimited: 429, CodeUploadQuotaExceeded: 429,
        CodeStorageUnavailable: 503, CodeServerBusy: 503, CodeInternal: 500,
    }
    for code, want := range cases {
        if got := code.HTTPStatus(); got != want { t.Errorf("%s: got %d want %d", code, got, want) }
    }
    if got := ErrorCode("nope").HTTPStatus(); got != 500 { t.Errorf("unknown code: got %d", got) }
}

func TestAppErrorUnwrap(t *testing.T) {
    base := errors.New("disk")
    e := &AppError{Code: CodeStorageUnavailable, Message: "空間不足", Err: base}
    if !errors.Is(e, base) { t.Fatal("Unwrap must expose Err") }
    var ae *AppError
    if !errors.As(fmt.Errorf("wrap: %w", e), &ae) || ae.Code != CodeStorageUnavailable { t.Fatal("As failed") }
}
```

- [ ] **Step 3: Run `go test ./internal/domain/` — expect FAIL（undefined）**

- [ ] **Step 4: 實作上述型別；`HTTPStatus` 用 map，未知 code 回 500**

- [ ] **Step 5: Run `go test ./internal/domain/` — expect PASS**

- [ ] **Step 6: Commit** `feat(domain): actor, path status and error codes`

---

### Task 2: 設定解析與驗證

**Files:**
- Create: `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces:
  - `type Config struct { DataDir, ViewAddr, AdminAddr, PublicHost string }`
  - `func DefaultDataDir(goos string) string` — `linux`→`/srv/pagehub`，`darwin`→`/usr/local/var/pagehub`，其他→`""`
  - `func Parse(args []string, goos string) (Config, error)` — 解析 `serve` 之後的旗標：`--data-dir`、`--view-addr`（預設 `:8765`）、`--admin-addr`（預設 `:8766`）、`--public-host`（預設空）。用 `flag.NewFlagSet(..., flag.ContinueOnError)`，輸出導到 `io.Discard`，錯誤由呼叫端印。
  - `var ErrUsage = errors.New("usage")`；旗標錯誤以 `fmt.Errorf("%w: ...", ErrUsage)` 回傳（main 依此回 exit code 2）

- [ ] **Step 1: Write the failing tests**

```go
func TestParseDefaults(t *testing.T) {
    c, err := Parse(nil, "linux")
    if err != nil { t.Fatal(err) }
    if c.DataDir != "/srv/pagehub" || c.ViewAddr != ":8765" || c.AdminAddr != ":8766" || c.PublicHost != "" { t.Fatalf("%+v", c) }
    c, _ = Parse(nil, "darwin")
    if c.DataDir != "/usr/local/var/pagehub" { t.Fatal(c.DataDir) }
}

func TestParseUnsupportedOSRequiresDataDir(t *testing.T) {
    if _, err := Parse(nil, "windows"); !errors.Is(err, ErrUsage) { t.Fatal("want usage error when no default data dir") }
    if _, err := Parse([]string{"--data-dir", "C:/x"}, "windows"); err != nil { t.Fatal(err) }
}

func TestParseRejectsRelativeDataDir(t *testing.T) {
    if _, err := Parse([]string{"--data-dir", "data"}, "linux"); !errors.Is(err, ErrUsage) { t.Fatal("relative data dir must be rejected") }
}

func TestParseRejectsBadPublicHost(t *testing.T) {
    for _, h := range []string{"http://10.0.0.8", "10.0.0.8:8765", "host/x", "u@host", "0.0.0.0", "bad_host!"} {
        if _, err := Parse([]string{"--public-host", h}, "linux"); !errors.Is(err, ErrUsage) { t.Errorf("%q accepted", h) }
    }
    for _, h := range []string{"10.0.0.8", "pagehub.local", "pc-01"} {
        if _, err := Parse([]string{"--public-host", h}, "linux"); err != nil { t.Errorf("%q: %v", h, err) }
    }
}

func TestParseRejectsSameAddr(t *testing.T) {
    if _, err := Parse([]string{"--view-addr", ":9000", "--admin-addr", "0.0.0.0:9000"}, "linux"); !errors.Is(err, ErrUsage) { t.Fatal("same port must be rejected") }
}
```

- [ ] **Step 2: Run `go test ./internal/config/` — expect FAIL**

- [ ] **Step 3: 實作 `Parse`／`DefaultDataDir`**

驗證規則：DataDir 必須 `filepath.IsAbs`；PublicHost 若非空，必須是合法 IPv4（不可為 unspecified）或 hostname（`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`）；兩個 addr 以 `net.SplitHostPort` 取 port，port 相同即拒絕。

- [ ] **Step 4: Run `go test ./internal/config/` — expect PASS**

- [ ] **Step 5: Commit** `feat(config): flag parsing and validation`

---

### Task 3: 內網 IPv4 偵測與 HostResolver

**Files:**
- Create: `internal/config/detect.go`
- Test: `internal/config/detect_test.go`

**Interfaces:**
- Consumes: `Config.PublicHost`（Task 2）
- Produces:
  - `type Detector struct { RouteProbe func() (net.IP, error); InterfaceAddrs func() ([]net.Addr, error) }`
  - `func DefaultDetector() Detector` — RouteProbe：`net.Dial("udp4", "10.255.255.255:9")` 取 `LocalAddr`（不送資料）；InterfaceAddrs：`net.InterfaceAddrs`
  - `func (d Detector) Detect() (ip net.IP, candidates []net.IP, err error)` — 規則（§19）：RouteProbe 成功且是非 loopback 私有 IPv4 → 回它；否則列舉介面中非 loopback 的私有 IPv4（`ip.IsPrivate()`），唯一一個 → 回它；多個 → 回第一個並附 candidates（呼叫端印警告）；零個 → 回 `127.0.0.1`、candidates 為空、`err = ErrLoopbackOnly`
  - `type HostResolver struct { Override string; Detector Detector; Now func() time.Time; TTL time.Duration }`
  - `func (r *HostResolver) Host() string` — Override 非空直接回；否則 Detect 結果快取 `TTL`（預設 30 秒），併發安全（`sync.Mutex`）

- [ ] **Step 1: Write the failing tests**

```go
func addrs(ss ...string) func() ([]net.Addr, error) { /* 回 *net.IPNet 列表 */ }

func TestDetectPrefersRouteProbe(t *testing.T) {
    d := Detector{RouteProbe: func() (net.IP, error) { return net.ParseIP("10.0.207.166"), nil },
        InterfaceAddrs: addrs("192.168.1.5/24", "10.0.207.166/24")}
    ip, cands, err := d.Detect()
    if err != nil || ip.String() != "10.0.207.166" || len(cands) != 0 { t.Fatal(ip, cands, err) }
}

func TestDetectFallsBackToSingleInterface(t *testing.T) {
    d := Detector{RouteProbe: func() (net.IP, error) { return nil, errors.New("no route") },
        InterfaceAddrs: addrs("127.0.0.1/8", "192.168.1.5/24", "8.8.8.8/32")}
    ip, _, err := d.Detect()
    if err != nil || ip.String() != "192.168.1.5" { t.Fatal(ip, err) }
}

func TestDetectMultipleCandidatesReported(t *testing.T) {
    d := Detector{RouteProbe: func() (net.IP, error) { return net.ParseIP("8.8.8.8"), nil },
        InterfaceAddrs: addrs("192.168.1.5/24", "10.0.0.8/24")}
    ip, cands, err := d.Detect()
    if err != nil || ip == nil || len(cands) != 2 { t.Fatal(ip, cands, err) }
}

func TestDetectLoopbackOnly(t *testing.T) {
    d := Detector{RouteProbe: func() (net.IP, error) { return nil, errors.New("x") }, InterfaceAddrs: addrs("127.0.0.1/8")}
    ip, _, err := d.Detect()
    if !errors.Is(err, ErrLoopbackOnly) || ip.String() != "127.0.0.1" { t.Fatal(ip, err) }
}

func TestHostResolverOverrideAndCache(t *testing.T) {
    calls := 0
    now := time.Unix(0, 0)
    r := &HostResolver{Detector: Detector{RouteProbe: func() (net.IP, error) { calls++; return net.ParseIP("10.0.0.8"), nil },
        InterfaceAddrs: addrs()}, Now: func() time.Time { return now }, TTL: 30 * time.Second}
    r.Host(); r.Host()
    if calls != 1 { t.Fatalf("cached: calls=%d", calls) }
    now = now.Add(31 * time.Second); r.Host()
    if calls != 2 { t.Fatalf("expired: calls=%d", calls) }
    if (&HostResolver{Override: "pc-01"}).Host() != "pc-01" { t.Fatal("override") }
}
```

- [ ] **Step 2: Run `go test ./internal/config/ -run 'Detect|HostResolver'` — expect FAIL**
- [ ] **Step 3: 實作 `detect.go`**
- [ ] **Step 4: Run — expect PASS**
- [ ] **Step 5: Commit** `feat(config): intranet IPv4 detection with 30s cache`

---

### Task 4: 程序鎖

**Files:**
- Create: `internal/storage/lock.go`
- Test: `internal/storage/lock_test.go`

**Interfaces:**
- Produces:
  - `var ErrLocked = errors.New("data directory is in use by another pagehub process")`
  - `type Lock struct{ f *os.File }`；`func AcquireLock(dataDir string) (*Lock, error)`；`func (l *Lock) Release() error`
  - 實作：開 `<dataDir>/pagehub.lock`（`O_CREATE|O_RDWR`, 0600），`syscall.Flock(fd, LOCK_EX|LOCK_NB)`；`EWOULDBLOCK` → `ErrLocked`。檔案加 build tag `//go:build linux || darwin`。

- [ ] **Step 1: Write the failing tests**

第二個持鎖者必須是**另一個程序**（同程序測試不能代表真實情境）。用 helper process 模式：

```go
func TestHelperHoldLock(t *testing.T) {
    if os.Getenv("PAGEHUB_LOCK_HELPER") == "" { t.Skip() }
    l, err := AcquireLock(os.Getenv("PAGEHUB_LOCK_DIR"))
    if err != nil { os.Exit(3) }
    fmt.Println("locked"); os.Stdout.Sync()
    time.Sleep(10 * time.Second); l.Release()
}

func TestAcquireLockFailsWhenHeldByOtherProcess(t *testing.T) {
    dir := t.TempDir()
    cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldLock$")
    cmd.Env = append(os.Environ(), "PAGEHUB_LOCK_HELPER=1", "PAGEHUB_LOCK_DIR="+dir)
    out, _ := cmd.StdoutPipe(); cmd.Start(); defer cmd.Process.Kill()
    // 讀到 "locked" 後才繼續
    if _, err := AcquireLock(dir); !errors.Is(err, ErrLocked) { t.Fatalf("want ErrLocked, got %v", err) }
}

func TestAcquireLockSucceedsWithStaleFile(t *testing.T) {
    dir := t.TempDir()
    os.WriteFile(filepath.Join(dir, "pagehub.lock"), []byte("old pid 123"), 0600)
    l, err := AcquireLock(dir)
    if err != nil { t.Fatal(err) }
    l.Release()
}

func TestLockReleasedWhenHolderKilled(t *testing.T) {
    // 啟動 helper、讀到 "locked"、Kill 並 Wait，再 AcquireLock 必須成功
}
```

- [ ] **Step 2: Run `go test ./internal/storage/ -run Lock` — expect FAIL**
- [ ] **Step 3: 實作 `lock.go`**
- [ ] **Step 4: Run — expect PASS**
- [ ] **Step 5: Commit** `feat(storage): OS exclusive process lock`

---

### Task 5: 資料目錄配置

**Files:**
- Create: `internal/storage/layout.go`
- Test: `internal/storage/layout_test.go`

**Interfaces:**
- Produces: `func InitLayout(dataDir string) error` — 建立 `dataDir`（若不存在）與 `sites`、`tmp`、`operations`、`trash`，皆 0700；已存在則把權限修正為 0700。目錄存在但不可寫 → 回錯誤（包含路徑）。`const SitesDir, TmpDir, OperationsDir, TrashDir = "sites", "tmp", "operations", "trash"`

- [ ] **Step 1: Write the failing tests**

```go
func TestInitLayoutCreatesDirs(t *testing.T) {
    root := filepath.Join(t.TempDir(), "data")
    if err := InitLayout(root); err != nil { t.Fatal(err) }
    for _, d := range []string{"", "sites", "tmp", "operations", "trash"} {
        fi, err := os.Stat(filepath.Join(root, d))
        if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 { t.Errorf("%s: %v %v", d, fi, err) }
    }
    if err := InitLayout(root); err != nil { t.Fatal("must be idempotent:", err) }
}

func TestInitLayoutUnwritable(t *testing.T) {
    if os.Geteuid() == 0 { t.Skip("root bypasses permissions") }
    parent := t.TempDir(); os.Chmod(parent, 0o500); defer os.Chmod(parent, 0o700)
    if err := InitLayout(filepath.Join(parent, "data")); err == nil { t.Fatal("want error") }
}
```

- [ ] **Step 2: Run — expect FAIL**
- [ ] **Step 3: 實作**
- [ ] **Step 4: Run — expect PASS**
- [ ] **Step 5: Commit** `feat(storage): data directory layout`

---

### Task 6: SQLite store、PRAGMA 與 migration

**Files:**
- Create: `internal/store/store.go`, `internal/store/migrate.go`, `internal/store/migrations/0001_init.sql`
- Test: `internal/store/store_test.go`
- Modify: `go.mod`／`go.sum`（加入 `modernc.org/sqlite`）

**Interfaces:**
- Produces:
  - `type DB struct{ *sql.DB }`；`func Open(path string) (*DB, error)` — `sql.Open("sqlite", path)`，`SetMaxOpenConns(1)`，執行並讀回驗證四個 PRAGMA（§14.2），任一不符回錯
  - `func (db *DB) Migrate(ctx context.Context) error`；`var ErrSchemaTooNew = errors.New(...)`
  - `const SchemaVersion = 1`
  - migration 以 `embed.FS` 載入 `migrations/*.sql`，依檔名數字排序，每個檔案在一個交易內套用並寫入 `schema_migrations(version, applied_at)`；若 DB 內最大 version > 程式已知最大 version → `ErrSchemaTooNew`，且不做任何寫入

- [ ] **Step 1: 確認依賴版本** — `go get modernc.org/sqlite@latest`，檢查 `go.mod` 的 `go` 指令仍為 `1.24`（若被升級，改選能在 1.24 build 的較舊版本，並在 commit message 記下版本）。`go build ./...` 成功。

- [ ] **Step 2: 寫 `0001_init.sql`**，表與限制照 §14.1 表格（含本次審查修正）：
  - `users`：`role TEXT NOT NULL CHECK(role IN ('admin','user'))`、`username TEXT NOT NULL UNIQUE`
  - `nodes`：`id INTEGER PRIMARY KEY AUTOINCREMENT`、`path TEXT NOT NULL UNIQUE COLLATE BINARY`、`parent_id INTEGER REFERENCES nodes(id)`、`kind TEXT NOT NULL CHECK(kind IN ('folder','page'))`、`created_by INTEGER REFERENCES users(id)`、`created_at INTEGER NOT NULL`
  - `page_details`：`node_id INTEGER PRIMARY KEY REFERENCES nodes(id)`、`owner_id INTEGER NOT NULL REFERENCES users(id)`、`title`、`entry`、`size_bytes`、`file_count`、`revision INTEGER NOT NULL`、`updated_at`
  - `revision_seq(id INTEGER PRIMARY KEY AUTOINCREMENT)`
  - `sessions`、`api_tokens`（`token_hash UNIQUE`）、`uploads`、`fs_operations`、`audit_log`、`schema_migrations` 照 §14.1
  - 索引：`nodes(parent_id)`、`page_details(owner_id)`、`uploads(expires_at)`、`sessions(expires_at)`、`audit_log(occurred_at)`

- [ ] **Step 3: Write the failing tests**

```go
func openTemp(t *testing.T) *DB { db, err := Open(filepath.Join(t.TempDir(), "pagehub.db")); if err != nil { t.Fatal(err) }; t.Cleanup(func(){ db.Close() }); return db }

func TestOpenSetsPragmas(t *testing.T) {
    db := openTemp(t)
    for pragma, want := range map[string]string{"foreign_keys": "1", "journal_mode": "wal", "synchronous": "2", "busy_timeout": "5000"} {
        var got string
        db.QueryRow("PRAGMA " + pragma).Scan(&got)
        if got != want { t.Errorf("%s=%s want %s", pragma, got, want) }
    }
    if db.Stats().MaxOpenConnections != 1 { t.Fatal("MaxOpenConns must be 1") }
}

func TestMigrateIdempotentAndCreatesTables(t *testing.T) {
    db := openTemp(t); ctx := context.Background()
    if err := db.Migrate(ctx); err != nil { t.Fatal(err) }
    if err := db.Migrate(ctx); err != nil { t.Fatal("second migrate:", err) }
    for _, tbl := range []string{"users","nodes","page_details","revision_seq","sessions","api_tokens","uploads","fs_operations","audit_log","schema_migrations"} {
        var n int
        db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", tbl).Scan(&n)
        if n != 1 { t.Errorf("missing table %s", tbl) }
    }
}

func TestSchemaConstraints(t *testing.T) {
    db := openTemp(t); db.Migrate(context.Background())
    // kind CHECK
    if _, err := db.Exec(`INSERT INTO nodes(path,kind,created_at) VALUES('a','bogus',0)`); err == nil { t.Error("kind CHECK missing") }
    // path UNIQUE（folder 與 page 共用）
    db.Exec(`INSERT INTO nodes(path,kind,created_at) VALUES('em','folder',0)`)
    if _, err := db.Exec(`INSERT INTO nodes(path,kind,created_at) VALUES('em','page',0)`); err == nil { t.Error("path must be unique across kinds") }
    // foreign key
    if _, err := db.Exec(`INSERT INTO nodes(path,parent_id,kind,created_at) VALUES('x/y',999,'page',0)`); err == nil { t.Error("FK not enforced") }
}

func TestNodeIDAndRevisionNeverReused(t *testing.T) {
    db := openTemp(t); db.Migrate(context.Background())
    r1, _ := db.Exec(`INSERT INTO revision_seq DEFAULT VALUES`); id1, _ := r1.LastInsertId()
    db.Exec(`DELETE FROM revision_seq`)
    r2, _ := db.Exec(`INSERT INTO revision_seq DEFAULT VALUES`); id2, _ := r2.LastInsertId()
    if id2 <= id1 { t.Fatalf("revision reused: %d then %d", id1, id2) }
    n1, _ := db.Exec(`INSERT INTO nodes(path,kind,created_at) VALUES('p','page',0)`); a, _ := n1.LastInsertId()
    db.Exec(`DELETE FROM nodes WHERE id=?`, a)
    n2, _ := db.Exec(`INSERT INTO nodes(path,kind,created_at) VALUES('p','page',0)`); b, _ := n2.LastInsertId()
    if b <= a { t.Fatalf("node id reused: %d then %d", a, b) }
}

func TestMigrateRefusesNewerSchema(t *testing.T) {
    db := openTemp(t); ctx := context.Background(); db.Migrate(ctx)
    db.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES(99, 0)`)
    var before int; db.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&before)
    if err := db.Migrate(ctx); !errors.Is(err, ErrSchemaTooNew) { t.Fatalf("got %v", err) }
    var after int; db.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&after)
    if before != after { t.Fatal("must not write when refusing") }
}
```

- [ ] **Step 4: Run `go test ./internal/store/` — expect FAIL**
- [ ] **Step 5: 實作 `store.go`、`migrate.go`**
- [ ] **Step 6: Run — expect PASS**
- [ ] **Step 7: Commit** `feat(store): sqlite open with verified pragmas and embedded migrations`

---

### Task 7: 雙 listener 組裝、CLI 與生命週期

**Files:**
- Create: `internal/httpview/handler.go`, `internal/httpadmin/handler.go`, `internal/app/app.go`, `cmd/pagehub/main.go`
- Test: `internal/app/app_test.go`, `cmd/pagehub/main_test.go`

**Interfaces:**
- Consumes: `config.Config`、`config.HostResolver`（Task 2–3）、`storage.AcquireLock`／`InitLayout`（Task 4–5）、`store.Open`／`Migrate`（Task 6）
- Produces:
  - `func httpview.New() http.Handler` — M0：`GET`／`HEAD` 任何路徑回 200 `text/plain` "pagehub view (M0)"，加 `X-Content-Type-Options: nosniff`；其他方法 405；不讀、不設 cookie
  - `func httpadmin.New() http.Handler` — M0：`GET /` 回 200 "pagehub admin (M0)"，加 `X-Frame-Options: DENY`、`X-Content-Type-Options: nosniff`、`Referrer-Policy: no-referrer`、`Cache-Control: no-store`
  - `type Options struct { Config config.Config; Logger *slog.Logger; Ready chan<- Addrs }`；`type Addrs struct{ View, Admin net.Addr }`
  - `func app.Run(ctx context.Context, opt Options) error` — 順序：`AcquireLock` → `InitLayout` → `store.Open(<data>/pagehub.db)` → `Migrate` → `net.Listen` view 與 admin（任一失敗：關閉已開的 listener 並回錯）→ 送出 `Ready` → 兩個 `http.Server`（`ReadHeaderTimeout: 10s`、`IdleTimeout: 120s`、`MaxHeaderBytes: 64<<10`，不設全域 WriteTimeout）→ 任一 `Serve` 異常結束或 `ctx.Done()` → 兩者 `Shutdown`（30 秒逾時）→ 關 DB → 釋放鎖。啟動時 log 一行分享網址 `http://<HostResolver.Host()>:<view port>/` 與管理網址；偵測到多個候選或只有 loopback 時 log 警告並提示 `--public-host`。
  - CLI：`pagehub serve [flags]`、`pagehub version`；exit code 0 正常、1 執行錯誤、2 用法錯誤（`errors.Is(err, config.ErrUsage)` 或未知子命令）。SIGINT／SIGTERM 取消 ctx。`func run(args []string, stdout, stderr io.Writer) int` 供測試。

- [ ] **Step 1: Write the failing tests**

```go
func cfg(t *testing.T) config.Config { return config.Config{DataDir: filepath.Join(t.TempDir(), "d"), ViewAddr: "127.0.0.1:0", AdminAddr: "127.0.0.1:0", PublicHost: "127.0.0.1"} }

func TestRunServesBothAndShutsDown(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    ready := make(chan Addrs, 1); done := make(chan error, 1)
    go func() { done <- Run(ctx, Options{Config: cfg(t), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Ready: ready}) }()
    a := <-ready
    for _, u := range []string{"http://" + a.View.String() + "/x", "http://" + a.Admin.String() + "/"} {
        resp, err := http.Get(u); if err != nil || resp.StatusCode != 200 { t.Fatal(u, err) }
    }
    cancel()
    if err := <-done; err != nil { t.Fatal(err) }
}

func TestRunFailsWhenAdminPortTaken(t *testing.T) {
    busy, _ := net.Listen("tcp", "127.0.0.1:0"); defer busy.Close()
    c := cfg(t); c.AdminAddr = busy.Addr().String()
    viewPortFree := /* 預先挑一個空 port 填入 c.ViewAddr */
    if err := Run(context.Background(), Options{Config: c, Logger: discard}); err == nil { t.Fatal("want error") }
    // view port 必須已被釋放：能再次 Listen 成功
    l, err := net.Listen("tcp", c.ViewAddr); if err != nil { t.Fatal("view listener leaked:", err) }; l.Close()
}

func TestRunRefusesSecondInstance(t *testing.T) {
    // 第一個 Run 在背景跑到 Ready；同 DataDir 第二個 Run 必須回 errors.Is(err, storage.ErrLocked)
}

func TestRunFailsBeforeListeningWhenDataDirUnwritable(t *testing.T) {
    // DataDir 放在 0500 的父目錄下；Run 回錯，且 Ready 從未送出
}

func TestViewHandlerNeverSetsCookie(t *testing.T) {
    rec := httptest.NewRecorder()
    req := httptest.NewRequest("GET", "/a/", nil); req.AddCookie(&http.Cookie{Name: "pagehub_session", Value: "x"})
    httpview.New().ServeHTTP(rec, req)
    if rec.Header().Get("Set-Cookie") != "" || rec.Header().Get("X-Content-Type-Options") != "nosniff" { t.Fatal(rec.Header()) }
    rec = httptest.NewRecorder(); httpview.New().ServeHTTP(rec, httptest.NewRequest("POST", "/", nil))
    if rec.Code != 405 { t.Fatal(rec.Code) }
}
```

`cmd/pagehub/main_test.go`：

```go
func TestRunExitCodes(t *testing.T) {
    var out, errb bytes.Buffer
    if c := run([]string{"version"}, &out, &errb); c != 0 { t.Fatal(c) }
    if c := run([]string{"bogus"}, &out, &errb); c != 2 { t.Fatal(c) }
    if c := run([]string{"serve", "--public-host", "http://x"}, &out, &errb); c != 2 { t.Fatal(c) }
}
```

- [ ] **Step 2: Run `go test ./internal/app/ ./internal/httpview/ ./cmd/...` — expect FAIL**
- [ ] **Step 3: 實作 handler 佔位、`app.Run`、`main.go`**
- [ ] **Step 4: Run — expect PASS**
- [ ] **Step 5: 手動 smoke** — `go run ./cmd/pagehub serve --data-dir $(mktemp -d)/d --view-addr 127.0.0.1:18765 --admin-addr 127.0.0.1:18766`，log 顯示兩個網址；`curl -i` 兩個 port 各回 200；Ctrl-C 後程序在 30 秒內結束。
- [ ] **Step 6: Commit** `feat(app): dual listener lifecycle and serve CLI`

---

### Task 8: M0 驗收、交接紀錄、Codex 審查

**Files:**
- Modify: `docs/design.md`（§22.1 追加一列）

- [ ] **Step 1: 全部驗證**

```bash
go vet ./...
go test ./...
go test -race ./...
for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do GOOS=${t%/*} GOARCH=${t#*/} CGO_ENABLED=0 go build -o /dev/null ./cmd/pagehub || echo "FAIL $t"; done
```
Expected: 全部成功、沒有 `FAIL`。

- [ ] **Step 2: 在 §22.1 追加一列**：commit id、M0 完成內容、實際執行的驗證、未驗證項目（Linux 實機運作未驗證——只做了交叉編譯）、下一步 M1a。

- [ ] **Step 3: Commit** `docs: M0 handoff record`

- [ ] **Step 4: Codex 審查**

```bash
codex exec --sandbox read-only --skip-git-repo-check -C "$HOME/go/src/pagehub" \
  "審查 pagehub M0 的變更：git diff <M0 起點>..HEAD。對照 docs/design.md §12–19、§21.2 M0 驗收門檻與 docs/superpowers/plans/2026-12-16-m0-foundation.md。可以執行 go test ./... 驗證。指出 bug、契約不符、缺漏測試，依嚴重度排序。只做審查，不修改檔案。"
```

- [ ] **Step 5: 評估每一條意見**（成立就修並補測試；不成立在 §22 記錄理由），全部處理完才進 M1a。
