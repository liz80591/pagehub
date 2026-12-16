# pagehub

公司內網的 HTML 頁面發佈服務。同仁上傳一個 HTML（或 zip、或整個資料夾），拿到可分享的內網網址；也可以讓 Claude Code 代為發佈。

- **瀏覽端** `:8765`：只讀，分享出去的網址都在這裡。不列出任何頁面。
- **管理端** `:8766`：登入、發佈、我的頁面、全部頁面（admin）、帳號管理（admin）、AI 發佈、`/api/v1`、`/llms.txt`。

單一執行檔，資料放在一個資料目錄（SQLite＋檔案），不需要其他服務。支援 Linux 與 macOS（amd64／arm64）。

## 快速開始（本機試用）

```bash
make build
make admin ADMIN_USER=boss     # 互動輸入密碼，資料在 tmp/dev-data
make run                        # 開 http://<本機IP>:8766/ 登入
```

`make help` 列出所有指令。

## 部署到公司主機

1. 編譯（或從 `make release` 的 `dist/` 取對應平台的檔案）：`make build`
2. 先看會做什麼（不需 sudo、帳號還沒建也可以）：`make install-dry PUBLIC_HOST=10.0.0.8 USER_ACCOUNT=pagehub`
3. **Linux**：建立服務帳號再安裝
   ```bash
   sudo useradd --system --home-dir /srv/pagehub --shell /usr/sbin/nologin pagehub
   sudo bin/pagehub install --public-host 10.0.0.8
   ```
   **macOS**：預設以執行 sudo 的管理者帳號跑服務（`--user` 可改）
   ```bash
   sudo bin/pagehub install --public-host 10.0.0.8
   ```
4. 建立第一個管理者。服務執行中會鎖住資料目錄，所以先停、建立、再啟動；以服務帳號執行，檔案擁有者才正確：
   ```bash
   # Linux
   sudo systemctl stop pagehub
   sudo -u pagehub /usr/local/bin/pagehub admin create boss --data-dir /srv/pagehub
   sudo systemctl start pagehub

   # macOS（<你> 換成安裝時的服務帳號，預設是執行 sudo 的帳號）
   sudo launchctl bootout system/local.pagehub
   sudo -u <你> /usr/local/bin/pagehub admin create boss --data-dir /usr/local/var/pagehub
   sudo launchctl bootstrap system /Library/LaunchDaemons/local.pagehub.plist
   ```
5. 防火牆放行 8765、8766 入站。

安裝內容：執行檔 `/usr/local/bin/pagehub`；Linux systemd unit `/etc/systemd/system/pagehub.service`；macOS LaunchDaemon `/Library/LaunchDaemons/local.pagehub.plist`（開機即執行，不需登入），crash 自動重啟。資料目錄預設 Linux `/srv/pagehub`、macOS `/usr/local/var/pagehub`。

**macOS 注意**：關閉自動睡眠；若開了防火牆，到 系統設定 → 網路 → 防火牆 → 選項 允許 `/usr/local/bin/pagehub` 接受連入。

資料目錄只能含英數字與 `. _ - /`；Linux 不可放在 `/home`、`/root` 底下（服務沙箱看不到）。重新執行 `install` 會先停服、更新執行檔與設定，再重新啟動。

`--public-host` 是分享網址用的 IP 或主機名稱；不給時自動偵測內網 IPv4（多張網卡時會在 log 警告，建議明確指定）。

移除開機啟動：`sudo pagehub uninstall`（資料、執行檔、log 都保留）。

## 日常維運

下表以 Linux 為例（服務帳號 `pagehub`、資料 `/srv/pagehub`）；macOS 把帳號換成安裝時的服務帳號、資料目錄換成 `/usr/local/var/pagehub`，停／啟用下表的 launchctl 指令。

| 事情 | 做法 |
|---|---|
| 看 log | Linux `journalctl -u pagehub -f`；macOS `/usr/local/var/log/pagehub.log` |
| 管理者忘記密碼 | 停服 → `sudo -u pagehub /usr/local/bin/pagehub admin set-password boss --data-dir /srv/pagehub` → 啟動 |
| 備份 | 停服 → `sudo -u pagehub /usr/local/bin/pagehub backup /backup/pagehub-20261216 --data-dir /srv/pagehub` → 啟動 |
| 停／啟服務 | Linux `sudo systemctl stop|start pagehub`；macOS `sudo launchctl bootout system/local.pagehub`／`sudo launchctl bootstrap system /Library/LaunchDaemons/local.pagehub.plist` |
| 換 IP | 改 `--public-host` 後重新 `install`；同仁改 `~/.config/pagehub/config` 的 `server` 或重新下載 skill |

備份是**停服備份**：服務執行中會拒絕（取不到程序鎖）。備份目錄含 `pagehub.db`（`VACUUM INTO` 快照）、`sites/`、`manifest.json`；不含 tmp、trash。DB 內有帳號密碼 hash 與 token hash，備份請以同等權限保管。

### 還原

1. 停服。
2. 把原資料目錄改名保留（不要直接刪）。
3. 建立新的資料目錄，放入備份的 `pagehub.db` 與 `sites/`。
4. 修正擁有者與權限：Linux `sudo chown -R pagehub: /srv/pagehub && sudo chmod 700 /srv/pagehub && sudo chmod 600 /srv/pagehub/pagehub.db`；macOS 把 `pagehub:` 換成 `<服務帳號>:`、路徑換成 `/usr/local/var/pagehub`。
5. 啟動，登入確認頁面都在、網址能開。

## AI 發佈（Claude Code）

登入後到「AI 發佈」頁：一行指令安裝 skill → 產生 token → 在自己的終端機執行設定指令貼上 token → 在對話裡說「發佈到 pagehub」。沒裝 skill 的 AI 可以讀 `http://<IP>:8766/llms.txt`。API 不提供刪除。

## 開發

- Go 1.24；`make check`（vet、test、race、四平台編譯）。
- 設計文件：`docs/design.md`（§22.1 為交接紀錄）。
- 已知未驗證：Linux 實機運作（只交叉編譯與產生設定的測試）、Windows／PowerShell 範例、主機斷電的耐久性。
