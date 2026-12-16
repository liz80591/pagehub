# pagehub — 常用指令。輸入 `make` 或 `make help` 看清單。
#
# 可覆寫的變數（例：make run VIEW_ADDR=:9000）
DATA_DIR    ?= $(CURDIR)/tmp/dev-data
VIEW_ADDR   ?= :8765
ADMIN_ADDR  ?= :8766
PUBLIC_HOST ?=
ADMIN_USER  ?= admin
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
.PHONY: help build run dev admin backup test race vet fmt check cross clean clean-data \
        install uninstall review

help: ## 顯示這份說明
	@awk 'BEGIN{FS=":.*## "} /^[a-zA-Z_-]+:.*## /{printf "  \033[36m%-12s\033[0m %s\n",$$1,$$2}' $(MAKEFILE_LIST)
	@echo ""
	@echo "  變數：DATA_DIR=$(DATA_DIR)"
	@echo "        VIEW_ADDR=$(VIEW_ADDR) ADMIN_ADDR=$(ADMIN_ADDR) PUBLIC_HOST=$(PUBLIC_HOST)"

## ── 開發 ─────────────────────────────────────────────

build: ## 編譯本機版本到 bin/pagehub
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) $(PKG)

run: build ## 啟動服務（資料放 tmp/dev-data，Ctrl-C 停止）
	@mkdir -p "$(DATA_DIR)"
	$(BIN) serve $(SERVE_FLAGS)

dev: ## 不先編譯，直接 go run 啟動
	@mkdir -p "$(DATA_DIR)"
	go run $(PKG) serve $(SERVE_FLAGS)

admin: build ## 建立第一個 admin（ADMIN_USER=帳號，會互動詢問密碼）【M2 起可用】
	$(BIN) admin create --data-dir "$(DATA_DIR)" $(ADMIN_USER)

backup: build ## 停服備份資料目錄到 BACKUP_DIR【M5 起可用；服務執行中會拒絕】
	$(BIN) backup --data-dir "$(DATA_DIR)" "$(BACKUP_DIR)"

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

install: build ## 安裝成開機自動啟動服務（systemd / launchd）【M5 起可用，需 sudo】
	sudo $(BIN) install

uninstall: build ## 移除開機自動啟動（不刪資料）【M5 起可用，需 sudo】
	sudo $(BIN) uninstall

## ── 清理 ─────────────────────────────────────────────

clean: ## 刪除編譯產物 bin/ dist/
	rm -rf bin dist

clean-data: ## 刪除本機開發資料 tmp/dev-data（會詢問確認）
	@printf "刪除 $(DATA_DIR)？[y/N] "; read ans; [ "$$ans" = y ] && rm -rf "$(DATA_DIR)" && echo 已刪除 || echo 取消
