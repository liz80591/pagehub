# pagehub — 常用指令。輸入 `make` 或 `make help` 看清單。
#
# 可覆寫的變數（例：make run VIEW_ADDR=:9000）
DATA_DIR    ?= $(CURDIR)/tmp/dev-data
VIEW_ADDR   ?= :8765
ADMIN_ADDR  ?= :8766
PUBLIC_HOST ?=
ADMIN_USER  ?= admin
USER_ACCOUNT ?=
BACKUP_DIR  ?= $(CURDIR)/tmp/backup-$(shell date +%Y%m%d-%H%M%S)
BASE        ?= $(shell git rev-list --max-parents=0 HEAD 2>/dev/null)

BIN      := bin/pagehub
PKG      := ./cmd/pagehub
VERSION  := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD_DATE := $(shell git log -1 --format=%cd --date=short 2>/dev/null || date +%Y-%m-%d)
LDFLAGS  := -s -w -X main.version=$(VERSION) -X pagehub/internal/web.BuildDate=$(BUILD_DATE)
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

SERVE_FLAGS = --data-dir "$(DATA_DIR)" --view-addr "$(VIEW_ADDR)" --admin-addr "$(ADMIN_ADDR)" \
              $(if $(PUBLIC_HOST),--public-host "$(PUBLIC_HOST)")

.DEFAULT_GOAL := help
.PHONY: help build run dev admin admin-password backup test race vet fmt check cross release clean clean-data \
        install install-dry uninstall review

help: ## 顯示這份說明
	@awk 'BEGIN{FS=":.*## "} \
		/^## ──/ {t=$$0; sub(/^## ── */,"",t); gsub(/─/,"",t); sub(/ +$$/,"",t); printf "\n\033[1m%s\033[0m\n",t; next} \
		/^[a-zA-Z_-]+:.*## / {printf "  \033[36m%-16s\033[0m%s\n",$$1,$$2}' $(MAKEFILE_LIST)
	@printf "\n\033[1m可覆寫的變數\033[0m（例：make run VIEW_ADDR=:9000）\n"
	@printf "  \033[36m%-16s\033[0m%s\n" DATA_DIR "$(DATA_DIR)" VIEW_ADDR "$(VIEW_ADDR)" ADMIN_ADDR "$(ADMIN_ADDR)" \
		PUBLIC_HOST "$(or $(PUBLIC_HOST),（自動偵測）)" ADMIN_USER "$(ADMIN_USER)" USER_ACCOUNT "$(or $(USER_ACCOUNT),（install 預設）)"

## ── 開發 ─────────────────────────────────────────────

build: ## 編譯本機版本到 bin/pagehub
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) $(PKG)

run: build ## 啟動服務（資料放 tmp/dev-data，Ctrl-C 停止）
	@mkdir -p "$(DATA_DIR)"
	$(BIN) serve $(SERVE_FLAGS)

dev: ## 不先編譯，直接 go run 啟動
	@mkdir -p "$(DATA_DIR)"
	go run $(PKG) serve $(SERVE_FLAGS)

admin: build ## 建立 admin（ADMIN_USER=帳號，會互動詢問密碼）
	$(BIN) admin create $(ADMIN_USER) --data-dir "$(DATA_DIR)"

admin-password: build ## 重設帳號密碼（ADMIN_USER=帳號；忘記密碼救援，需先停服）
	$(BIN) admin set-password $(ADMIN_USER) --data-dir "$(DATA_DIR)"

backup: build ## 停服備份資料目錄到 BACKUP_DIR（服務執行中會拒絕）
	$(BIN) backup "$(BACKUP_DIR)" --data-dir "$(DATA_DIR)"

## ── 品質 ─────────────────────────────────────────────

test: ## 跑全部測試
	go test ./...

race: ## 跑全部測試（含 race detector）
	go test -race ./...

vet: ## go vet
	go vet ./...

fmt: ## 格式化程式碼
	gofmt -w $$(git ls-files '*.go')

check: vet test race cross ## 合併前完整檢查：vet + test + race + 四平台編譯

release: clean cross ## 產生四平台發行檔與 SHA256SUMS 到 dist/
	cd dist && shasum -a 256 pagehub-* > SHA256SUMS && cat SHA256SUMS

cross: ## 交叉編譯四個平台到 dist/
	@set -e; for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; out=dist/pagehub-$(VERSION)-$$os-$$arch; \
		echo "build $$out"; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $$out $(PKG); \
	done

review: ## 請 Codex 唯讀審查 BASE..HEAD 的變更（例：make review BASE=abc123）
	codex exec --sandbox read-only --skip-git-repo-check -C "$(CURDIR)" \
		"審查 pagehub 的變更：git diff $(BASE)..HEAD。對照 docs/design.md §12–22 與 docs/superpowers/plans/ 下對應的計畫。可執行 go test ./... 驗證。指出 bug、契約不符、缺漏測試，依嚴重度排序。只做審查，不修改檔案。"

## ── 部署（在部署機上執行）────────────────────────────

install-dry: build ## 只列出 install 會做什麼，不變更系統
	$(BIN) install --dry-run $(if $(USER_ACCOUNT),--user "$(USER_ACCOUNT)") $(if $(PUBLIC_HOST),--public-host "$(PUBLIC_HOST)")

install: build ## 安裝成開機自動啟動服務（systemd / launchd，需 sudo；USER_ACCOUNT= 指定服務帳號）
	sudo $(BIN) install $(if $(USER_ACCOUNT),--user "$(USER_ACCOUNT)") $(if $(PUBLIC_HOST),--public-host "$(PUBLIC_HOST)")

uninstall: build ## 移除開機自動啟動（不刪資料，需 sudo）
	sudo $(BIN) uninstall

## ── 清理 ─────────────────────────────────────────────

clean: ## 刪除編譯產物 bin/ dist/
	rm -rf bin dist

clean-data: ## 刪除本機開發資料 tmp/dev-data（會詢問確認）
	@printf "刪除 $(DATA_DIR)？[y/N] "; read ans; [ "$$ans" = y ] && rm -rf "$(DATA_DIR)" && echo 已刪除 || echo 取消
