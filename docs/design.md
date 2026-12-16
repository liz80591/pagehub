# pagehub — 內網 HTML 發佈服務 設計文件

> **實作與協作入口**：既有需求在 §1–11；2026-12-16 新增的工程設計、API 契約、復原流程與 Claude／Codex 開發順序在 [§12](#12-實作設計與文件使用方式2026-12-16-補充) 至 §22。所有新增內容為實作提案，保留原有【已定】需求。


> 標記說明：**【已定】** = 需求方明確決定；**【提案】** = 設計者補的預設，實作前可推翻，未推翻就照做。
>
> 畫面 mockup（可點擊）：`.superpowers/brainstorm/*/content/screens-v7.html`。文件與 mockup 衝突時以文件為準。

## 1. 目的

公司同仁常和 AI 討論出 HTML 報告／分析頁，需要一個地方「丟上去就有網址」給內網其他同仁看。
目前做法是在自己電腦臨時開 `python -m http.server`，問題是 session 一關就斷、IP 會變、只有一個人能發佈。

pagehub 是部署在**固定 IP、長期開機的公司機**上的 Go 服務：
同仁上傳 HTML（單檔或 zip）→ 選擇要放的路徑 → 服務回傳 `http://<內網IP>:<瀏覽port>/<路徑>/` 網址。
同仁大多用 Claude Code，因此也提供 API 與可下載的 skill，讓 AI 在對話中直接代為發佈。

**成功的樣子**：任何同仁 30 秒內完成一次發佈並拿到可分享的網址（網頁或請 AI 代發皆可）；網址長期有效；拿到網址的人都看得到、只有本人能改。

## 2. 目標 / 非目標 / 反目標

**目標**
- 同仁（多人）各自登入發佈、覆蓋、刪除自己的頁面。【已定】
- 支援單一 HTML 與多檔 zip。【已定】
- 發佈後立即回傳完整網址。【已定】
- 內網匿名可瀏覽已發佈頁面（不需登入就能看），但**不提供任何公開清單**：要看頁面得先拿到網址。【已定】
- 提供 HTTP API ＋個人 token，以及 pagehub 上可下載的發佈 skill，讓 Claude Code 代為發佈。【已定：採 API＋skill，不做 MCP】

**非目標（v1 不做）**
- 外網存取、HTTPS、網域名稱。
- 頁面版本歷史／回滾，包含「保留上一版」。【已定】
- 頁面存取權限（某頁只給某些人看）；網址加亂數防猜。路徑被猜到就算了。【已定】
- 修改已發佈頁面的路徑（搬家）。要換網址就刪除重發。【已定】
- 同仁自行註冊帳號。【已定】
- MCP 接口；非 Claude Code 的 AI 工具整合。【已定】
- 線上編輯 HTML。
- 處理頁面引用的外部資源（CDN 連不連得到）。【已定】
- 「生成本地 HTML 報告」那一段 AI 行為（見 §11，另案設計）。

**反目標（做出來但這樣就算失敗）**
- 發佈出去的頁面能藉由 JS 操作管理功能或 API（刪別人的頁、改帳號、冒用 token）。
- 有人能覆蓋或刪除別人發佈的頁面（admin 除外）。
- 上傳惡意 zip 能寫到資料目錄以外（zip slip）或塞爆磁碟。
- 已發出去的網址因為服務升級或重啟而失效。
- 匿名訪客能列出所有頁面（包含逛資料夾網址）。

## 3. 限制

- 語言：Go。【已定】
- 部署機：固定 IP 的公司機，長期運作。【已定】
- 作業系統：**Linux 與 macOS 都要支援**（還沒決定用哪台）。【已定】
- 帳號：**服務自管帳號**（不接 GitLab / AD）。【已定】
- 網址中的 IP：程式**自動偵測當下的內網 IP** 組網址，不要求手動設定。【已定】
  - 【提案】偵測規則：預設路由所在網卡的第一個非 loopback IPv4；同時提供 `--public-host` 旗標可覆寫（多網卡誤判時的逃生口，預設不用）。
  - 網址一律在「回傳／顯示當下」組出，資料庫只存相對路徑，IP 變了也不用改資料。

## 4. 做法比較

### 4.1 服務架構

| 做法 | 說明 | 取捨 |
|---|---|---|
| **A. 單一 Go binary + SQLite + 伺服器端渲染（html/template，少量原生 JS）** | 管理畫面由 Go 模板產生，樣式與模板用 `embed` 打包進 binary | 部署只有一個檔案＋一個資料目錄；畫面互動簡單足夠；**採用** |
| B. Go API + 前端 SPA（React/Vue） | 前後端分離 | 多一套 node 建置鏈，對這個規模不划算 |
| C. 只做 API + CLI 上傳，不做管理畫面 | 最小 | 非 RD 同仁不會用 CLI |

**採用 A**。【提案】SQLite 用純 Go 驅動 `modernc.org/sqlite`（免 cgo，交叉編譯方便）。【提案】

### 4.2 AI 代發佈

| 做法 | 取捨 |
|---|---|
| **A. HTTP API ＋ skill 內附 curl 腳本** | pagehub 只多幾支 API；任何能跑 shell 的 AI 工具可用。**採用【已定】** |
| B. pagehub 內建 MCP 接口 | 不能跑 shell 的工具也能用，但多一套協定；同仁多用 Claude Code，用不到 |
| C. 發 `pagehub publish` CLI 執行檔 | 要分 OS 發版、處理更新，最麻煩 |

## 5. 端口設計【已定：瀏覽與管理分開】

| Port | 用途 | 內容 |
|---|---|---|
| **8765**（`--view-addr`） | 瀏覽 | 只讀靜態檔案。首頁是說明頁（不列頁面）。**不設任何 cookie、不提供任何寫入 API** |
| **8766**（`--admin-addr`） | 管理 | 登入、上傳、我的頁面、帳號管理、全部頁面、`/api/v1/*`、skill 下載 |

（port 號為【提案】，皆可用旗標改；都綁 `0.0.0.0` 讓內網可連。）

### 為什麼要分開，以及「分開還不夠」的地方（實作必讀）

發佈的 HTML 會執行任意 JS。分 port 後兩邊是**不同 origin**，頁面 JS 讀不到管理端的回應。但：

- **Cookie 不分 port**：同一個 IP 下，8766 設的 cookie 瀏覽器也會帶去 8765，而且 **SameSite 不擋**（同 host 不同 port 屬於同一個 site）。因此發佈頁可以對 `http://IP:8766/...` 發出「帶著登入 cookie 的跨 origin 請求」（CSRF）。
- 防線（全部要做）：
  1. 管理端 session cookie：`HttpOnly`，名稱固定（如 `pagehub_session`）。
  2. 管理端**所有以 cookie 驗證的非 GET 請求**檢查 `Origin`（缺 Origin 時退而看 `Referer`）必須等於管理端自身 origin，否則 403。另加 CSRF token（表單隱藏欄位／`X-CSRF-Token` header）雙保險。
  3. 管理端 GET 不得有副作用。
  4. 管理端回應加 `X-Frame-Options: DENY`。
  5. 瀏覽端回應加 `X-Content-Type-Options: nosniff`；瀏覽端**忽略**請求帶來的 cookie（不讀、不用）。
  6. **`/api/v1/*` 只接受 `Authorization: Bearer <token>`，完全不看 cookie**。不回任何 CORS header，因此瀏覽器中的頁面 JS 帶自訂 `Authorization` header 會卡在 preflight；即使送出也沒有 token 可用。
  7. **防「頁面把 cookie 塞給管理端」**（cookie tossing）：發佈頁的 JS 可在同一 IP 設 cookie，瀏覽器會帶去 8766，可能讓受害者在攻擊者的帳號裡操作。單一 IP、無 HTTPS 下無法根除（`__Host-` 前綴需 HTTPS），**採降低風險並接受殘餘**：【已定】
     - 同一請求出現多個 `pagehub_session` cookie → 視為異常，清除並強制重新登入。
     - 登入成功一律發新 session（不沿用請求帶來的）。
     - 管理端右上角固定顯示目前登入者的顯示名稱。
     - 殘餘風險的理由：能這樣做的只有有帳號的同仁，惡意頁面與其擁有者留在系統可追查；API（token）不受影響。
- 【提案】瀏覽端不加 CSP 沙箱：會弄壞 AI 產出頁常用的 inline script / CDN 圖表。

## 6. 資料模型與目錄規則

### 6.1 路徑、資料夾與頁面

- 路徑規則【提案】：1～4 層，每層 `[a-z0-9][a-z0-9_-]{0,63}`（小寫英數、`-`、`_`）。不收中文與空白。保留字：`_` 開頭的頂層（給系統用，如 `/_static`）。
- 一個路徑**要嘛是資料夾、要嘛是頁面**，不會兩者都是。
- **頁面（page）**：一次發佈 = 一個頁面，佔用一個路徑。
  - **可以放在最上層**（如 `q4-report`），不強制放進資料夾。【已定】
  - 頁面不可巢狀：頁面底下不能有任何東西。
  - 擁有權：頁面屬於**第一個發佈它的人**。只有擁有者與 admin 能覆蓋、刪除。
  - **路徑不能修改**。【已定】
  - **刪除後路徑立即釋放**，任何人可再用，不設保留期。【已定】
- **資料夾（folder）是實體**：【已定】
  - 記錄路徑、建立者、建立時間。**可以是空的**；最後一個頁面刪掉後資料夾仍保留。
  - 任何登入者都能建立資料夾（發佈畫面「＋ 新增資料夾」），也能把頁面放進任何人建的資料夾。發佈到 `a/b/c` 時若 `a`、`a/b` 不存在，自動建立（建立者 = 發佈者）。【提案】
  - **只有 admin 能刪資料夾**。空資料夾直接刪；非空資料夾**連同底下所有子資料夾與頁面一起刪**，刪前跳一次確認視窗列出會被刪的頁面與擁有者（不需輸入名稱）。【已定：admin 兩種都能做，相信管理者】
  - 建立者只是資訊，不代表擁有權。【提案】
  - 資料夾在磁碟上對應 `sites/<path>/` 目錄（空資料夾就是空目錄）。
- **匿名瀏覽不列清單**：`/`、資料夾網址（如 `/em/`）皆不列出內容；資料夾網址回 404。【已定】

### 6.2 發佈時的路徑判定

| 情況 | 一般使用者 | admin |
|---|---|---|
| 路徑沒人用 | ✓ 可發佈（綠） | 同左 |
| 路徑是自己的頁面 | ⚠ 黃色警告「發佈會整個覆蓋」，按鈕改「覆蓋並發佈」，**不再跳確認、不留舊版** | 同左 |
| 路徑是別人的頁面 | ✖ 紅色擋下，按鈕不能按 | ⚠ 黃色「以管理者身分覆蓋，擁有者不變」 |
| 路徑是資料夾 | ✖ 擋下（「這是資料夾」） | 同左 |
| 路徑在某頁面底下 | ✖ 擋下 | 同左 |
| 格式不合 | ✖ 擋下並說明規則 | 同左 |

網頁版在輸入路徑當下即時檢查；API 有同一套檢查（§10）。【已定（覆蓋與擋下的行為）／提案（表格其餘列）】

### 6.3 上傳內容處理

- **兩段式上傳**：選好檔案就先上傳到暫存區並分析（大小、檔案數、安全檢查、Big5 檔名、入口候選），回傳暫存 id；按「發佈」時帶暫存 id ＋路徑＋入口才正式放上去。**暫存 1 小時未發佈自動清除**。單一 HTML 也走同一流程。【提案】
- **單一 HTML**：存成該目錄的 `index.html`，網址為 `/<路徑>/`。
- **zip**：
  - 解壓到該目錄。若 zip 內只有一個頂層資料夾，自動剝掉那層。
  - 入口：根目錄有 `index.html` → 網址 `/<路徑>/`；沒有 `index.html` 但根目錄恰好一個 `.html` → 網址 `/<路徑>/<那個檔>`；否則讓使用者從所有 `.html` 中選入口（存在 page 記錄裡）。
  - 入口不是 `index.html` 時，打開 `/<路徑>/` 以 302 轉址到入口檔（不顯示目錄列表）。【提案】
  - 頁面內的子目錄網址（如 `/<路徑>/detail/`）沒有 `index.html` 時回 404，不列目錄。【提案】
  - 檔名編碼：zip 未標 UTF-8 旗標的檔名，嘗試以 Big5 解碼後收下；解不出來那個檔拒收並提示。【提案】
  - 安全：拒絕絕對路徑、`..`、symlink；限制解壓後總大小與檔案數；只接受一般檔案。
- **覆蓋**：整個目錄換新（先解到暫存目錄，成功後 rename 置換，失敗不留半套）。網址不變。
- **限制**【提案，旗標可調】：上傳 ≤ 50 MB；zip 解壓後 ≤ 200 MB、≤ 2,000 個檔案；總磁碟用量不設上限，admin 畫面顯示用量。
- **頁面標題**：取入口 HTML 的 `<title>`，抓不到用路徑最後一段。

### 6.4 SQLite 表【提案】

- `users`：id, username（唯一）, display_name, password_hash（bcrypt）, role（`admin`/`user`）, must_change_password, disabled, created_at
- `folders`：id, path（唯一）, created_by, created_at
- `pages`：id, path（唯一）, owner_id, title, entry（入口檔相對路徑）, size_bytes, file_count, created_at, updated_at
- `sessions`：token_hash, user_id, csrf_token, expires_at（伺服器端 session，登出即刪；效期 7 天滑動）
- `api_tokens`：id, user_id, name（如「我的 MacBook」）, token_hash, last_used_at, created_at, revoked_at
- `uploads`：id, user_id, tmp_dir, original_name, analysis（JSON）, expires_at
- `audit_log`：時間, user_id, 來源（web / api）, 動作（publish / overwrite / delete / folder_create / folder_delete / user_create / user_disable / password_reset / token_create / token_revoke / login_fail）, 對象, 內容摘要

`folders.path` 與 `pages.path` 不可重複（同一路徑不能同時出現在兩張表），由程式在同一個交易內檢查。

### 6.5 磁碟配置

```
<data-dir>/
  pagehub.db
  sites/<path>/...      ← 瀏覽端直接以此為根（網址最上層 = sites/）
  tmp/                  ← 上傳與解壓暫存
```

- 網址最上層對應 `<data-dir>/sites/`，與 binary 或原始碼放哪裡無關。
- `--data-dir` 預設值依 OS：Linux `/srv/pagehub`、macOS `/usr/local/var/pagehub`。**不使用目前工作目錄當預設**（開機自動啟動時工作目錄不同，會讀到空資料）。【提案】

## 7. 帳號【已定：服務自管、只有 admin 開帳號】

- 角色兩種：`admin`、`user`。
- **第一個 admin**：`pagehub admin create <username>` 子命令（互動輸入密碼）。【提案】
- admin 在畫面上新增帳號 → 系統產生初始密碼顯示一次 → 使用者首次登入**強制改密碼**。
- **登入頁顯示「沒有帳號或忘記密碼？請找管理者：小王、Linda」**，名單即時取自啟用中的 admin 的 display_name。【已定】
- 使用者可自行改密碼；忘記密碼由 admin 重設（同樣產生一次性初始密碼）。
- admin 可停用帳號（停用即踢掉所有 session、**所有 API token 失效**）；停用者的頁面保留不刪，admin 可轉移或刪除。
- 登入失敗節流：同帳號連續 5 次失敗鎖 5 分鐘（記憶體計數即可）。【提案】
- 密碼至少 8 碼，不做複雜度規則。【提案】

## 8. 畫面設計

（詳見 mockup v7，可切換 admin／一般身分。）

### 8.1 瀏覽端

- `/`：說明頁「公司內網的頁面發佈服務。頁面不公開列出，請向發佈者索取網址。」＋「我要發佈頁面 →」連到 8766。**不列任何頁面、無搜尋**。
- 404：「找不到這個頁面」＋回首頁連結；資料夾網址、不存在的路徑都顯示這頁。

### 8.2 登入／改密碼

- 登入：帳號、密碼、管理者名單提示。
- 首次登入或被重設 → 「設定新密碼」頁，改完才能進其他畫面。

### 8.3 我的頁面（登入後首頁）

- 自己的頁面列表：標題、完整網址、更新時間、[複製網址][開啟][更新內容][刪除]。「更新內容」= 帶著固定路徑進發佈畫面。
- 底部說明：路徑不能修改；刪除後路徑立即可被他人使用。

### 8.4 發佈畫面

- ① 檔案：拖曳或選擇；選完即上傳分析，顯示大小、標題（zip 另顯示檔數、剝除頂層、Big5 轉換數）。
- ② 放在哪裡：資料夾樹（含「🏠 最上層（不放資料夾）」、空資料夾標「空」、既有頁面灰色不可選、「＋ 在 X 底下新增資料夾」）→ 路徑 = 選定資料夾 + 名稱輸入框；下方即時顯示 §6.2 的狀態。
- 名稱預設取檔名去副檔名、轉小寫、非法字元換 `-`。
- zip 需選入口時，② 下方出現「入口頁」下拉（列出候選 `.html` 與其 `<title>`）。
- ③ [發佈]／[覆蓋並發佈]／[以管理者身分覆蓋]，依狀態變化；擋下時不能按。

### 8.5 發佈完成

大大的網址＋[複製網址][開啟]＋[再發佈一個][回我的頁面]。

### 8.6 全部頁面（admin 專用）

- 目錄樹表格：資料夾與頁面一起列出，欄位為路徑、類型（資料夾 · N 頁／空／頁面）、擁有者或建立者、大小、更新、操作。
- 篩選：全部／空資料夾／停用者的頁面。
- 頁面操作：[開啟][轉移…][刪除]；資料夾操作：[刪除資料夾]（確認視窗見 §6.1）。
- 一般使用者看不到此分頁，也不能存取其網址（403）。

### 8.7 帳號管理（admin 專用）

使用者列表（帳號、顯示名稱、角色、狀態、頁面數）＋ [新增帳號] [重設密碼] [停用/啟用] [轉移頁面…]。

### 8.8 AI 發佈（所有登入者）【已定：skill 放在管理端頁面上供查看與下載】

- 獨立分頁「AI 發佈」，三步驟：① 安裝 skill（可複製的一行安裝指令，伺服器網址已填好；[下載 zip]；版本與更新日期）② token 管理（列表：名稱、最後使用、[撤銷]；輸入名稱 [產生]，只顯示一次）③ 對話用法範例。
- 右半部 **skill 內容預覽**：顯示 `SKILL.md` 實際內容，並連到 `/llms.txt`，讓同仁裝之前看得到 AI 會做什麼。
- 安裝指令提供 macOS/Linux（bash）與 Windows（PowerShell）兩個分頁。
- 詳細規格見 §10。

## 9. 部署與維運

- 單一 binary：`pagehub serve [--data-dir DIR] [--view-addr :8765] [--admin-addr :8766] [--public-host IP]`。
- **`sudo pagehub install` / `pagehub uninstall`**：依 OS 產生並啟用開機自動啟動設定（Linux systemd unit；macOS launchd **LaunchDaemon**，不需登入即執行），crash 自動重啟；uninstall 只移除啟動設定，不刪資料。【提案】
- **macOS 部署注意**（寫進 README，`install` 時能偵測就印警告）：
  - 關閉系統自動睡眠，否則睡著時連不到。
  - 若開了 macOS 防火牆，需手動把 pagehub 加入允許連入（背景執行時看不到允許視窗）。
- 防火牆：部署機需放行兩個 port 的入站。
- 備份：`pagehub backup <dest>` 子命令，SQLite 以 `VACUUM INTO` 做一致性快照並複製 `sites/`。【提案】
- log：存取 log（瀏覽端可關）、管理操作與 API 操作寫 audit_log。
- 暫存清理：背景每 10 分鐘清掉過期的 `uploads` 與其暫存目錄。【提案】

## 10. API 與 Claude Code skill【已定：做法 A】

### 10.1 Token

- 每人可有多個 token（以名稱區分裝置），只在產生當下顯示一次，資料庫只存 hash；可撤銷。【提案】
- 格式 `ph_` + 32 bytes 隨機值的 base62。【提案】
- 帳號停用 → 該帳號 token 全部失效；token 不會過期，直到撤銷。【提案】
- token 只能用於 `/api/v1/*`，不能拿來登入網頁。

### 10.2 端點（皆在 8766，`Authorization: Bearer <token>`，回 JSON）【提案】

| 方法 | 路徑 | 用途 |
|---|---|---|
| GET | `/api/v1/whoami` | 驗證 token，回帳號與顯示名稱（skill 首次設定時用） |
| GET | `/api/v1/check?path=em/x` | 回 `status`（`free` / `mine` / `taken` / `admin_override` / `folder` / `under_page` / `invalid`）、`owner`、`url`、`message`（中文提示） |
| POST | `/api/v1/publish` | multipart：`path`、`entry`（可省）、`overwrite`（bool），加上檔案，二擇一：**(a)** 一個 `file`（單一 HTML 或 zip）；**(b)** 多個 `files`，每個的 multipart filename 為相對路徑（如 `detail/sales.html`），伺服器依路徑重組目錄，等同 zip（同樣套用路徑安全與大小限制）。成功回 `url`、`title`、`created` 或 `overwritten` |
| GET | `/api/v1/pages` | 我的頁面列表（標題、路徑、網址、更新時間） |

- `publish` 一次完成上傳＋發佈（不走兩段式）；規則同 §6.2、§6.3。
- 路徑是自己的頁面但 `overwrite` 不為 true → 409，`status: mine`。skill 收到後先問使用者是否覆蓋再重送。
- zip 需選入口而沒給 `entry` → 422，附 `candidates`（路徑＋title）。
- 錯誤一律回 `{"error": "<code>", "message": "<中文說明>"}`。
- **v1 API 不提供刪除**，降低 AI 誤刪風險；刪除請到網頁。【提案，需求方未反對】
- 多檔模式 (b) 的目的：讓用戶端不需要 `zip` 指令（Git Bash 沒有、PowerShell 寫法不同），三個 OS 都只靠 `curl` 即可上傳整個資料夾。【已定】

### 10.2.1 給 AI 讀的說明 `GET /llms.txt`【已定】

- 管理端提供 `http://IP:8766/llms.txt`（不需登入、不含秘密），markdown 格式，產生時填入當下網址。
- 內容：pagehub 是什麼、取得 token 的位置（AI 發佈頁）、設定檔位置與格式、每支 API 的用法與錯誤碼、路徑規則、§6.2 狀態的意義與該怎麼跟使用者確認，以及**同一流程的 bash 與 PowerShell 兩套 curl 範例**（PowerShell 必須用 `curl.exe`，不是 `curl` 別名）。
- 原稿放 repo（如 `docs/llms.txt.tmpl`），以 `embed` 打包，與程式同版本。
- 沒裝 skill 的 AI 也能靠它發佈（「讀 http://IP:8766/llms.txt 然後幫我發佈」）。

### 10.3 Skill（由 pagehub 提供查看與下載）【已定】

- 查看與下載：「AI 發佈」頁（§8.8）；檔案 `GET http://IP:8766/skill/pagehub-publish.zip`（不需登入，內容不含秘密）。產生 zip 時把**伺服器當下的管理端網址寫進 skill**。
- 安裝：解壓到 `~/.claude/skills/pagehub-publish/`（Windows 為 `%USERPROFILE%\.claude\skills\pagehub-publish\`）。AI 發佈頁提供 bash 與 PowerShell 兩種一行安裝指令。
- **支援 macOS、Linux、Windows（含未裝 Git for Windows、只能用 PowerShell 的環境）**。【已定】
- **skill 只含 `SKILL.md`，不附腳本**。Claude 依當下 shell（bash 或 PowerShell）直接下 `curl` 指令；指令細節與範例讀 `<server>/llms.txt`。`SKILL.md` 只寫觸發時機、流程與規則。【已定：不維護 .sh/.ps1 兩套腳本】
- 觸發：「發佈到 pagehub」「分享到 pagehub」「上傳到 pagehub」之類。
- 設定檔：`~/.config/pagehub/config`（Windows `%USERPROFILE%\.config\pagehub\config`），內容 `server`、`token`；macOS/Linux 權限設 600，Windows 放在使用者家目錄即可。
- 首次使用：skill 請使用者到「AI 發佈」頁產生 token 貼回來 → 呼叫 `whoami` 驗證 → 寫入設定檔。**不詢問、不保存帳號密碼。**【已定】
- 每次發佈：依報告標題提議路徑 → `check` → 把狀態講給使用者確認（`mine` 要明確說會覆蓋，取得同意才帶 `overwrite=true`；`taken` 請換名）→ `publish`（單檔用 `file`，資料夾用多檔 `files`）→ 回報網址。
- 伺服器 IP 變更時，同仁改設定檔的 `server` 或重新下載 skill。

## 11. 留給實作者／待確認

**實作者自行決定（不需回問）**
- 套件選擇（路由用標準庫 `net/http` 即可）、畫面樣式細節（可參考 mockup v5）、模板結構、測試方式。
- AI 發佈區塊放在「我的頁面」裡或獨立分頁。
- 以下由實作者依常理處理（設計審閱時列出，非需求方決定）：
  - Origin 檢查比對請求的 Host（支援以 localhost 或主機名連管理端）。
  - API 上 admin 覆蓋別人頁面：`overwrite=true` 且 check 狀態為 `admin_override`。
  - 「轉移」：全部頁面中逐頁轉移；帳號管理中一次轉移某人全部頁面。
  - zip 檔名先判斷是否為合法 UTF-8（macOS 壓縮常不標旗標），不是才試 Big5。
  - 不分大小寫檔案系統（macOS 預設）上的 zip 內檔名衝突：拒收並提示。
  - 服務以專用帳號執行，不用 root。
  - 是否做 audit log 檢視畫面。
  - 防呆：不能停用自己、不能停用或降級最後一個 admin。
  - 每人同時待發佈的暫存上傳數量上限。

**另案（不在本文件範圍）**
- **本地 HTML 報告 skill**：既有基礎為 `~/go/src/em/.claude/skills/diagram-report`（本地 HTML＋Mermaid、頁面骨架、圖型選擇；em 的 `code-walkthrough`、`dba-domain-review` 也沿用它），但內含 em 專屬工具與路徑，需整理成通用版。觸發時機為「生成報告」「生成 HTML 報告」「生成本地報告」等，不使用 artifact，改在本機寫 HTML 並開瀏覽器方便討論；使用者說「發佈到 pagehub」時銜接 §10.3 的發佈 skill。待 pagehub 定案後另行設計（報告存放位置、樣式、與預設 artifact 行為的關係等）。

**後續可考慮（v1 不做）**
- 頁面版本保留與回滾。
- 頁面到期自動清除。
- API 刪除頁面。
- MCP 接口（若日後有不能跑 shell 的 AI 工具需求）。

---

## 12. 實作設計與文件使用方式（2026-12-16 補充）

本次已讀取 §1–11 與 `screens-v7.html`。目前來源目錄只有文件與 mockup，尚無 Go module、程式碼或測試；以下是待實作設計，不代表功能已完成。

- §1–11 保留需求討論成果；其中的【已定】仍為最高依據。
- §12–22 是 **Codex 的實作提案**，將原本留給實作者的細節收斂成預設。Claude 可直接據此開發；若有更好的方案，先在本文件記錄理由與契約影響，再改實作。
- 本補充細化或修正 §4–11 的【提案】時，以本補充為準；不可用它推翻【已定】需求。
- 畫面以 v7 為參考（HTML 的 `<title>` 雖仍寫 v5，實際檔名是 v7）。AI 發佈採獨立分頁，解決 §11 與 §8.8 的選項歧義。
- 本次範圍是可交付 Claude 的開發設計，不實作服務，也不處理另案的 HTML 報告 skill。

### 12.1 不可破壞的系統條件

1. 一個邏輯路徑只有一種身分：資料夾或頁面。頁面不可有子節點。
2. 路徑檢查只是預覽；真正寫入時必須重新驗證路徑、帳號狀態、角色、擁有者與覆蓋意圖。
3. 上傳分析成功前，檔案不可出現在瀏覽端；發佈失敗保留原頁。
4. 回傳發佈成功前，檔案與資料庫必須一致，audit 必須已提交。
5. 服務啟動先完成復原，再開兩個 HTTP listener；遇到無法判斷的磁碟狀態應停止啟動，保留現場。
6. 所有使用者輸入、HTML title、zip 檔名都是不可信文字；管理模板一律經 `html/template` 轉義。
7. 瀏覽端完全不能存取 DB、暫存、備份或憑證；管理與 API 共用業務規則，但使用不同驗證入口。

## 13. 程式架構與責任邊界

採單程序、雙 HTTP server、單 SQLite、一個本機資料目錄。v1 不支援多個服務實例共用資料目錄，也不支援 NFS／網路磁碟。

```mermaid
flowchart LR
  Browser[管理瀏覽器] --> Web[8766 Web handlers]
  Claude[Claude Code / curl] --> API[8766 API handlers]
  Web --> Auth[Session + Origin + CSRF]
  API --> Bearer[Bearer token]
  Auth --> Service[共用業務服務]
  Bearer --> Service
  Service --> Store[SQLite store]
  Service --> Content[上傳 / 發佈 / 復原]
  Content --> Disk[sites / tmp / trash]
  Visitor[匿名訪客] --> View[8765 唯讀 handler]
  View --> Store
  View --> Disk
```

建議目錄（先分清責任，不要求一開始產生所有空檔案）：

```text
cmd/pagehub/main.go            CLI、exit code、signal、組裝依賴
internal/config/              旗標、位址偵測、設定驗證
internal/domain/              Actor、PathStatus、UploadAnalysis、AppError
internal/store/               SQLite queries、transaction、embed migrations
internal/auth/                密碼、session、token、CSRF、登入節流
internal/content/             分析、解壓、安全檢查、入口與 title
internal/service/             Publish、Delete、Folder、Account、Transfer
internal/storage/             檔案操作、process lock、復原、磁碟用量
internal/httpadmin/           Web 與 /api/v1/* adapters、middleware
internal/httpview/            只讀路由與檔案回應
internal/web/                 embed 模板、CSS、原生 JS
internal/skill/               embed SKILL.md.tmpl、llms.txt.tmpl、zip
internal/platform/            systemd / launchd、OS 特有檔案操作
docs/design.md                本文件與協作記錄
```

- handler 只負責解碼、驗證入口、呼叫 service、編碼回應；不得直接 rename、SQL 修改或判斷擁有權。
- `service` 不依賴 `http.Request`。Web 與 API 都傳入 `Actor{UserID, Role, Source}`；角色在寫入鎖內重新確認，不能只信任 handler 的舊資料。
- 先使用 concrete type 與小介面；只在時鐘、亂數、檔案故障注入等真正需要替換的邊界建立介面，不做通用 repository framework。
- `go.mod` 最低版本先設 Go 1.24（現有機器是 1.24.6）；實際依賴版本在 M0 確認相容並鎖定，不能自動拉到要求更高 Go 版本的套件。
- 使用標準庫路由／template／embed／archive/zip／slog；沿用純 Go SQLite、bcrypt，另用 `golang.org/x/text` 處理 Big5 與 Unicode 正規化、`golang.org/x/net/html` 解析 title。套件版本由 M0 的 build 驗證，不在文件猜版本。

## 14. 資料庫與命名空間

### 14.1 路徑共用唯一鍵

§6.4 的兩張表可以交易檢查，但容易在資料夾／頁面兩條程式路徑漏掉檢查。改採共用 `nodes` 表，讓 DB 直接保證路徑唯一；對外概念仍為 folder 與 page，不改需求。

| 表 | 欄位與關鍵限制 |
|---|---|
| `users` | `id INTEGER PRIMARY KEY`、`username UNIQUE`、`display_name`、`password_hash`、`role CHECK(admin/user)`、`must_change_password`、`disabled`、`created_at` |
| `nodes` | `id INTEGER PRIMARY KEY`、`path UNIQUE COLLATE BINARY`、`parent_id REFERENCES nodes(id)`、`kind CHECK(folder/page)`、`created_by REFERENCES users(id)`、`created_at`；根節點不存表，頂層 parent 為 NULL |
| `page_details` | `node_id PRIMARY KEY REFERENCES nodes(id)`、`owner_id REFERENCES users(id)`、`title`、`entry`、`size_bytes`、`file_count`、`revision`（取自全域遞增序號，見下）、`updated_at` |
| `sessions` | `token_hash PRIMARY KEY`、`user_id`、`csrf_token`、`expires_at`、`created_at` |
| `api_tokens` | `id`、`user_id`、`name`、`token_hash UNIQUE`、`last_used_at`、`created_at`、`revoked_at` |
| `uploads` | `id`（高熵隨機識別碼）、`user_id`、`original_name`、`analysis_json`、`expires_at`、`created_at`；實體路徑由 id 推導，不信任用戶傳入路徑 |
| `fs_operations` | `id`、`kind`（publish/delete/folder_create/folder_delete）、`target_path`、`had_old`、`new_dir`、`old_dir`、`created_ancestors_json`、`created_at`；用於 §15 的復原 |
| `audit_log` | `id`、`occurred_at`、`actor_id`（CLI bootstrap 可 NULL）、`source`、`action`、`target`、`summary_json`、`request_id` |
| `revision_seq` | `id INTEGER PRIMARY KEY AUTOINCREMENT`；每次 publish 插入一列取得新 revision，全服務單調遞增、永不重用 |
| `schema_migrations` | 已套用 migration 的版本與時間 |

- `nodes.path` 是不含前後 `/` 的邏輯路徑；asset 檔名與 page 路徑使用不同驗證器。
- 父節點必須是 folder；`path` 必須等於父 path 加自身 segment；這兩條由持寫入鎖的 service 驗證，唯一鍵作最後防線。
- 刪除採明確的子樹交易，不對 user 使用 cascading delete。停用帳號不刪帳號列。
- **revision 是全域單調遞增值，不是每頁從 1 起算**（Codex 審查 P1）：頁面刪除後同路徑重建一定拿到更大的 revision，舊表單的 `expected_revision` 必定不符而回 409；ETag 只需 revision＋asset 路徑即可唯一。revision 不保證連續。`nodes.id` 另加 `AUTOINCREMENT` 避免 id 重用。
- 所有時間存 UTC Unix milliseconds；JSON 使用 RFC3339 UTC，畫面在瀏覽器轉當地時間。
- 加上 parent、owner、upload expiry、session expiry、audit time 索引。所有值使用 SQL 參數，不拼接使用者輸入。

### 14.2 SQLite 設定與程序鎖

- v1 `database/sql` 設 `MaxOpenConns(1)`，降低連線 PRAGMA 與交易複雜度；不要在 transaction 內呼叫外部 `db.Query`，避免等待自己。
- 設定並驗證 `foreign_keys=ON`、`synchronous=FULL`、`busy_timeout=5000`（每連線，經 DSN）；`journal_mode=WAL` 會寫入 DB 檔，**由 Migrate 在 schema 版本檢查通過後才設定**，確保舊 binary 拒絕較新 DB 時不修改它。DSN 以正確編碼的 `file:` URI 組成（目錄名含 `%`、`?`、`#` 也不會開錯檔）。若將來增加 connection pool，每個連線都須初始化連線級設定。
- Migration 在 listener 開啟前，以交易套用；較舊 binary 遇到較新 schema 時拒絕啟動。升級前備份，v1 不做自動降版 migration。
- `serve`、`admin create`、`backup` 都先取得 `<data-dir>/pagehub.lock` 的 OS 排他鎖。鎖檔保留無妨，鎖是否生效由 OS 決定，不以檔案存在判斷。

## 15. 發佈、覆蓋、刪除的一致性

### 15.1 為什麼不能只寫「rename 置換」

Go 的 `os.Rename` 不能直接覆蓋已存在的目錄；SQLite 的交易也不涵蓋 `sites/`。因此採「寫入序列化＋持久化操作記錄＋失敗回復」，保留原本 `sites/<path>/` 的實體配置，不引入可供使用者回滾的歷史版本。

```text
<data-dir>/
  pagehub.db / pagehub.db-wal / pagehub.db-shm
  pagehub.lock
  sites/<path>/...
  tmp/<upload-id>/...          已分析內容，不公開
  operations/<op-id>/new/...   本次待提交內容
  trash/<op-id>/old/...        尚待清理的舊內容，不公開
```

`sites`、`tmp`、`operations`、`trash` 必須在同一檔案系統：啟動時比對裝置 id，子目錄不可為 symlink，不符即拒絕啟動。資料目錄只允許服務帳號寫入，目錄 0700、一般檔案 0600；上傳檔不繼承 zip 的權限位元。瀏覽是經服務讀取，不需要檔案具有公開 OS 權限。

### 15.2 Publish 流程

1. 在私有 tmp 完成接收、解壓、內容驗證、入口選擇與 title，**並在此階段完成新內容檔案的 fsync**；過程不占全域內容鎖。鎖內只做 rename、父目錄 sync、DB commit，以縮短瀏覽端等待（Codex 審查風險項）；M1b 量測並記錄持鎖時間。Web 取得 upload id；API 在同一請求內得到同樣的 prepared content。
2. 取得全域 `contentMu.Lock()`。所有 namespace／owner／帳號權限變動都經這個鎖；重新驗證 actor、upload 擁有者與效期、完整路徑、覆蓋意圖、可選的 `expected_revision`。
3. 將新內容移到 `operations/<id>/new`，確定必要的檔案已 sync；先提交一筆 `fs_operations`，記錄原頁是否存在、待建立祖先與完整操作路徑，再更動 `sites/`。rename 後須 sync 受影響父目錄；任何 sync 失敗都不能回成功。
4. 建立缺少的祖先資料夾。覆蓋時先把 `sites/<path>` rename 到 `trash/<id>/old`，再把 new rename 到 `sites/<path>`；新發佈只做後者。此時瀏覽端的「查路徑＋open」會等待內容鎖，不會看見中間空窗。
5. 在單一 SQLite transaction 補齊 folder nodes、建立／更新 page details（覆蓋保留 owner、created_at，revision +1）、消耗 upload、寫 audit，並刪除該筆 `fs_operations`，然後 commit。
6. commit 成功後釋放鎖，回成功；舊內容與空 operation 目錄交給清理。清理失敗記錄告警並重試，不把已完成的發佈改回失敗。
7. commit 前出錯：依操作記錄回復舊內容，刪除僅本次建立且仍為空的祖先目錄。確認回復成功後才刪 operation row；回復失敗則停止接受新的內容存取並退出，留待下次啟動復原，不能繼續提供不一致頁面。

若 `Commit` 本身回錯，不可直接假定沒有提交並搬回舊檔：持鎖，以可用的新 DB connection 讀取 operation row 確認結果。row 仍在才回復；row 已不在表示業務交易已完成，保留新版；若無法確認，停止服務並交由啟動復原處理。這裡使用新連線前要關閉失效連線／交易，避免 MaxOpenConns(1) 自鎖。

upload 一旦進入操作就不能被暫存清理器搬動；同一 upload id 只能成功使用一次。失敗後允許重新上傳，不保證原 upload id 可重試。

### 15.3 復原規則

啟動時持 process lock，先讀 `fs_operations`。**記錄仍在代表業務交易尚未完成，回復到操作之前；記錄已刪代表業務交易已提交，只做垃圾清理。**

| 操作／磁碟狀態 | 復原動作 |
|---|---|
| 覆蓋，old 在 trash | 刪除 target 的新內容（若有），old rename 回 target |
| 覆蓋，old 不在 trash、new 仍在 operation | 舊 target 尚未搬動，驗證存在後保持原狀 |
| 新發佈，had_old=false | 若 new 已搬至 target，移除 target；清除未使用 new |
| 刪除，old 在 trash | old rename 回原 target |
| folder create／隱含祖先建立 | 回復本次新建的空目錄，既有資料夾保持原狀 |
| 記錄存在但目錄組合不符合以上合法階段 | 停止啟動並列出 operation id，要求人工檢查；不猜測、不直接清空 |

復原本身必須可重入：再次 crash 後仍可判斷。已恢復到 target、trash 已消失的刪除視為已回復；覆蓋先將新 target 移回 operation/new，再恢復 old，使下一次仍符合可判斷狀態。成功復原並 sync 後才刪除 operation row。正式開發時用每個 rename／commit 邊界的故障注入確認此協定。保證範圍：**程序被 kill** 時可完整復原（以故障注入測試）；**主機斷電**依賴檔案與父目錄 fsync 順序，須在 Linux 與 macOS 實機各驗證一次，交叉編譯不算驗證。

### 15.3.1 殘留目錄清理對照（Codex 審查 P2）

清理只在持 `contentMu` 寫鎖時進行（啟動時於復原完成後、執行期由清理器每 10 分鐘），因此不會與進行中的操作交錯。

| 磁碟狀態 | `fs_operations` 有對應 row？ | 代表 | 處理 |
|---|---|---|---|
| `operations/<id>/` | 有 | 操作未完成 | 交給 §15.3 復原，不清理 |
| `operations/<id>/` | 無 | 搬入 new 後、寫 row 前 crash；或已 commit 的空殼 | 立即刪除 |
| `trash/<id>/` | 有 | 操作未完成（舊內容待回復） | 交給復原 |
| `trash/<id>/` | 無 | 已 commit，舊內容是垃圾 | 立即刪除 |
| `tmp/<upload-id>/` | `uploads` 有且未過期 | 待發佈 | 保留 |
| `tmp/<upload-id>/` | 過期或無 `uploads` row | 垃圾 | 刪除 |
| `sites/` 下有目錄但無對應 node | — | 不應出現 | 不自動刪；啟動時列出警告，留待人工 |

上述殘留都計入 §16.1 的暫存／保留量與 admin 顯示的 tmp／trash 用量。

### 15.4 刪除、資料夾與轉移

- 頁面刪除／資料夾遞迴刪除同樣先記 operation，把整個 target 搬進 trash，再以 DB transaction 刪除節點、寫 audit、移除 operation。只有 commit 後路徑才釋放。
- admin 的資料夾刪除確認頁產生「子樹指紋」（子節點 id＋revision／owner）；POST 持鎖後重算。內容已改變回 409，重新顯示清單再確認，避免確認後有人新發佈卻被一起刪除。
- 建立空資料夾也套用 operation 協定。發佈隱含建立祖先不另開獨立提交，以免發佈失敗卻留下未登記目錄。
- owner 轉移只有 DB 交易；持同一內容鎖，目的帳號必須啟用。逐頁或整個帳號批次轉移都原子完成並寫 audit。

### 15.5 瀏覽與快取

- 瀏覽 handler 取得 `contentMu.RLock()`，查最長 page path 前綴、驗證資產相對路徑、開啟檔案並取得 metadata，隨即放鎖；之後用已開啟 file handle 回應。Linux／macOS 上原檔被 rename／unlink 後，既有讀取仍可完成，不需持鎖等慢速下載。
- 只對已登記的 page 提供內容；資料夾一律 404，不直接掛裸 `http.FileServer(sites)`。
- `/<page>` 308 至 `/<page>/`；根入口不是 index 時，`/<page>/` 302 至經 URL encoding 的入口。子目錄只找自己的 index.html，沒有則 404。
- 支援 GET／HEAD，其他方法 405；檔案可用 `http.ServeContent` 處理 Range／條件請求，但不得觸發目錄列表。
- HTML 與資產預設 `Cache-Control: no-cache`；ETag 包含 revision 與 asset 相對路徑。**呼叫 `http.ServeContent` 時 modtime 傳零值**，不輸出 Last-Modified、不做 `If-Modified-Since` 判斷，條件請求只看 ETag（Codex 審查 P2）。測試含只帶 If-Modified-Since、同秒覆蓋、刪除後重建。
- 一次 HTML 與後續多個資產請求可能跨越兩次發佈；v1 不提供跨請求版本快照保證。

## 16. 上傳與檔案安全契約

Web、單檔 API、zip API、多檔 API 必須共用一套 `PrepareContent`；不得因來源不同放寬驗證。

### 16.1 限制與資源管理

- 所有大小統一使用 MiB：原始檔案合計 ≤50 MiB、解壓／重組內容 ≤200 MiB、一般檔案 ≤2,000。HTTP body 上限另留 4 MiB multipart 開銷，各非檔案欄位 ≤8 KiB。
- **在呼叫 `zip.NewReader` 之前**自行解析 End of Central Directory（含 zip64 locator／record）（Codex 審查 P1）：宣稱 entry 數 > 2,000 或中央目錄 bytes > 4 MiB 即拒收（`unsafe_archive`），且中央目錄位移＋大小必須落在檔案範圍內。中央目錄大小上限同時限制了標準庫實際解析的記錄數，不依賴宣稱數量。測試加入「壓縮檔很小但 entries 極多」。
- 用串流讀取限制實際 bytes；zip header 的宣稱大小只能預檢，不能作為唯一依據。解壓逐檔累計，超過立即中止並清除。
- 路徑最多 32 個 asset 層級、UTF-8 全路徑 ≤1,024 bytes；資料夾 entries 也限 2,000，防止零大小目錄耗盡 inode。這不同於頁面 namespace 的 1–4 層。
- 預設每人最多 3 個待發佈 upload、全服務暫存總量上限 2 GiB、同時分析最多 2 個；超額回 429 或 503。正在接收與未提交 operation 也須計入保留量。
- 預設保留磁碟空間 1 GiB；依檔案系統可用空間做接收前與解壓中檢查，低於門檻拒絕新上傳。已發佈內容不設業務容量上限，但不能因此省略 I/O error 處理。
- 上傳每請求最長 5 分鐘；設定 ReadHeaderTimeout、IdleTimeout、header 大小，不用會截斷合法大上傳的短全域 WriteTimeout。另限制登入與 API 請求速率。
- 清理器每 10 分鐘清除過期 upload，與內容操作共用必要鎖；啟動時也清理沒有 DB／operation 引用的過期 tmp。不得清除仍被操作記錄引用的目錄。

### 16.2 檔名解碼與落盤

1. zip 有 UTF-8 旗標就必須為合法 UTF-8；沒有旗標先判斷 UTF-8，再嚴格嘗試 Big5。不能靠解碼器默默插入 replacement character 繼續接收。
2. 解碼後作 NFC 正規化，再檢查相對路徑。拒絕 NUL／控制字元、反斜線、絕對路徑、Windows drive／UNC、`.`／`..` segment、空 segment、symlink 與非一般檔案。zip 的普通目錄 entry 可建立；不接受特殊檔案型態。
3. 拒絕重複路徑、檔案／資料夾同名、Unicode 正規化或大小寫折疊後衝突；不以「後面的蓋前面的」處理。避免 Linux 接受但 macOS 無法部署。
4. 保留 Unicode 資產檔名，不把資產套用小寫 page slug 規則。拒絕 `.git`、`.env`、`.DS_Store`、`__MACOSX` 等隱藏／包裝檔時，對明確的 macOS 包裝垃圾可忽略並回報 ignored_count；其餘隱藏路徑直接拒絕，避免意外洩漏。剝頂層的判斷在清除包裝垃圾之後進行。
5. 只在新建的私有工作目錄落盤；檢查後仍用 traversal-resistant `os.Root` 存取邊界，不只用字串前綴判斷安全。
6. 多檔 multipart 要用 `MultipartReader` 並解析原始 `Content-Disposition` 的 filename；不得直接依賴會取 basename 的 `Part.FileName()`／`FormFile`，否則 `detail/sales.html` 會遺失目錄。原始 filename 同樣套用上述檢查。

單檔只接受副檔名 `.html`（忽略大小寫）或內容可解析的 zip；不信任 Content-Type。單 HTML 固定命名 index.html；zip／多檔必須至少含一個 `.html`。title 只解析入口，壓縮連續空白並限制 200 個 Unicode 字元；沒有 title 就用 slug。

### 16.3 入口與資產回應

- zip 可剝一層唯一頂層資料夾；多檔 `files` 的 filename 已是網站根相對路徑，**不剝頂層**，避免用戶端送 `detail/x.html` 卻被改路徑。
- 根 index.html 優先；否則根只有一個 HTML 時自選；其他情況回傳候選，entry 必須與分析結果中的實際檔名精確一致。
- 上傳落盤、`entry` 參數比對、瀏覽查找**共用同一個 `normalizeAssetPath`**（URL 解碼一次 → 安全檢查 → NFC）（Codex 審查 P2）：HTML 以 NFD 引用的檔名在 Linux 也能找到 NFC 落盤的檔案。測試含 NFD 檔名與 NFD 引用。
- 用 URL segment encoding 產生 entry redirect，禁止外部／`//` redirect。瀏覽 URL 對 encoded slash、反斜線、NUL、dot segment 採拒絕策略，不做反覆 decode。
- 瀏覽端加 nosniff；已知型別按副檔名輸出，未知型別用 application/octet-stream。回應 header 由服務產生，不能讓上傳內容指定。

## 17. 驗證、授權與 HTTP 邊界

### 17.1 Web session

- session 原值至少 32 bytes 加密亂數，DB 存 SHA-256；cookie 為 HttpOnly、SameSite=Lax、Path=/，不設 Domain。HTTP v1 無法設定有效的 Secure cookie，這是既定內網 HTTP 的限制。
- 登入頁 GET 先建立短效匿名 pre-session／CSRF；POST 登入也驗 Origin＋CSRF。登入成功旋轉 session，不能只保護登入後表單。
- cookie 驗證的所有 POST／PUT／PATCH／DELETE：Origin 完整比對 scheme＋host＋port；沒有 Origin 才解析 Referer，兩者皆無回 403。CSRF token 必須綁 session，使用常數時間比較。
- Web mutation 不允許改用 bearer 繞過 CSRF。API middleware 只讀 Authorization、不讀 cookie；OPTIONS 不開 CORS，回 405。
- 管理端只接受自動偵測位址、loopback、部署機 hostname 與明確設定 public-host 對應的管理 Host；不直接信任任意 Host／X-Forwarded-* 產生 origin 或安裝指令，降低 DNS rebinding 與 Host 注入問題。v1 不支援反向代理。
- session 7 天滑動有效，每小時最多續期一次；重設／修改密碼撤銷所有舊 session。自行修改後可發一個新 session。重設密碼同時撤銷 API tokens，避免遺失憑證持續有效。
- 首次改密碼前，只能存取改密碼頁、登出與必要靜態資產；token 生成、下載個人列表、上傳均不可用。token 驗證也檢查 disabled／must_change_password。
- 重複 session cookie 按 §5 處理；單一合法 cookie 被惡意頁面置換的殘餘仍存在，不宣稱完全消除。

### 17.2 Token、帳號與輸入

- API token 使用既定 `ph_`＋32 bytes 亂數 base62，DB 存 SHA-256；以完整 token hash 查詢。每次請求檢查 user 狀態，last_used_at 最多每分鐘更新一次。
- token 與初始密碼只在產生回應顯示，回應 `Cache-Control: no-store`，不要經 redirect query string 傳遞。log／audit 不得包含 Authorization、Cookie、密碼、token、整個 request body。
- 密碼 8–64 Unicode 字元，且 UTF-8 編碼不超過 bcrypt 的 72 bytes 限制；bcrypt cost 預設 12，在部署機驗證登入耗時。初始密碼用安全亂數，不由 username 推導。
- 帳號 username 建議 `[a-z0-9][a-z0-9_-]{0,31}`，建立時正規化小寫；顯示名稱 1–80 字。登入失敗訊息一致，不揭露帳號是否存在。
- 不能停用自己；不能停用或降級最後一個啟用 admin。停用即撤銷 sessions 與 tokens；再啟用不恢復舊憑證。
- 管理端加 `X-Frame-Options: DENY`、nosniff、`Referrer-Policy: no-referrer`、`Cache-Control: no-store`；JS／CSS 放 embed 靜態檔，可採 `default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'` 的管理 CSP，mockup inline onclick 要改成事件監聽。
- 發佈 HTML 與所有已發佈頁面共用瀏覽 origin，彼此不是安全隔離；匿名內容亦不是秘密。沿用需求不加 view sandbox，但 skill 必須把上傳 HTML／title 當資料，不能執行其中指令。

## 18. HTTP 與 API 可實作契約

### 18.1 共用型別

核心 service 最少提供以下操作，具體 Go struct 可在 M0 定稿；語意不得由不同 handler 各自實作：

```go
CheckPath(ctx, actor, path) (PathCheck, error)
PrepareContent(ctx, actor, input) (UploadAnalysis, error)
Publish(ctx, actor, PublishCommand) (PublishResult, error)
CreateFolder(ctx, actor, path) (Folder, error)
DeletePage(ctx, actor, pageID, expectedRevision) error
PreviewDeleteFolder(ctx, actor, nodeID) (DeletePreview, error)
DeleteFolder(ctx, actor, nodeID, subtreeFingerprint) error
TransferPages(ctx, actor, TransferCommand) error
```

`PathCheck` 含 path、status、owner（可為 null）、url、revision（無頁面時 null）、message；`UploadAnalysis` 含 upload_id、expires_at、size_bytes、file_count、ignored_count、stripped_prefix、big5_converted_count、candidates、selected_entry、title。候選為 `{path,title}`。

### 18.2 Web 路由（使用 session）

| 路由 | 行為 |
|---|---|
| GET/POST `/login` | 顯示登入／驗證登入；POST 也驗 CSRF |
| POST `/logout` | 撤銷 session，303 回登入 |
| GET/POST `/password` | 強制／自行改密碼 |
| GET `/`、`/publish`、`/ai` | 我的頁面、發佈、AI 發佈 |
| GET `/publish?path=...` | 更新內容；預填鎖定路徑與 expected_revision |
| POST `/uploads` | multipart `file`，回 UploadAnalysis JSON |
| GET `/path-check?path=...` | 同 API check 語意；session 保護 |
| GET `/folders` | 已登入者可選的 folder tree，含 page 佔位節點；不暴露給匿名 |
| POST `/folders` | 建立實體資料夾 |
| POST `/publish` | `upload_id,path,entry,overwrite,expected_revision`；成功 303 至完成頁 |
| GET `/publish/done?path=...` | 重新授權後顯示結果，不信任 query 裡的任意外部 url |
| POST `/pages/{id}/delete` | 本人或 admin 刪除，帶 expected_revision |
| POST `/tokens`、`/tokens/{id}/revoke` | 生成／撤銷自己的 token |
| GET `/admin/pages`、`/admin/users` | admin 專用列表 |
| POST `/admin/users` | 新增帳號；一次顯示初始密碼 |
| POST `/admin/users/{id}/reset-password`、`/disable`、`/enable` | admin 帳號維護 |
| GET/POST `/admin/folders/{id}/delete` | 預覽／確認遞迴刪除 |
| POST `/admin/pages/{id}/transfer`、`/admin/users/{id}/transfer-pages` | 單頁／全部轉移 |

Web mutation 全部驗證 CSRF。上傳與即時檢查用 fetch，同源帶 session；其他表單用 POST/303/GET，避免重新整理重送。發布成功前按鈕停用；網路錯誤保留輸入，不能顯示假成功。

### 18.3 API JSON

沿用 §10 的四個端點，不增加 API 刪除／使用者管理。正常回應不另包一層 data，列表為 `{ "pages": [...] }`；列表預設 50 筆、最多 200 筆，用 `limit` 與 `after_id` 游標。

```json
{
  "path": "em/q4-report",
  "status": "mine",
  "owner": {"id": 7, "display_name": "小王"},
  "url": "http://10.0.0.8:8765/em/q4-report/",
  "revision": 3,
  "message": "這是你的頁面，發佈將完整覆蓋內容。"
}
```

```json
{
  "path": "em/q4-report",
  "url": "http://10.0.0.8:8765/em/q4-report/",
  "title": "Q4 分析",
  "entry": "index.html",
  "result": "overwritten",
  "revision": 4
}
```

新建回 201、覆蓋回 200，`result` 固定為 `created` 或 `overwritten`，不用兩個互斥布林欄位。`whoami` 回 `{id,username,display_name,role}`。`check` 即使 status=invalid 仍回 200，因為它是檢查結果；publish 格式錯誤才回 400。

| HTTP | error code | 用途 |
|---|---|---|
| 400 | `invalid_path` / `invalid_request` / `unsafe_archive` | 路徑、欄位或不安全內容 |
| 401 | `unauthorized` | 缺 token、token 失效或帳號不可用 |
| 403 | `forbidden` / `csrf_failed` | 權限或 Web 來源／CSRF 問題 |
| 404 | `not_found` | 不存在的資源；不能借錯誤回傳別人的 upload 資訊 |
| 409 | `path_conflict` / `overwrite_required` / `revision_conflict` | 佔用、未明確覆蓋、檢查後被更新 |
| 410 | `upload_expired` | 本人 upload 已過期 |
| 413 | `upload_too_large` / `expanded_limit_exceeded` | 超過原始／解壓／檔數限制 |
| 422 | `entry_required` / `invalid_entry` / `no_html` | 入口缺少、無效或無 HTML |
| 429 | `rate_limited` / `upload_quota_exceeded` | 個人節流或暫存數量 |
| 503 | `storage_unavailable` / `server_busy` | 空間不足或處理資源不足 |
| 500 | `internal_error` | 未預期錯誤；不回 SQL、磁碟絕對路徑或 stack |

錯誤保留 §10 的 `error,message`，可另帶 `status,path,candidates,request_id`；不以中文 message 作客戶端判斷依據。

```json
{
  "error": "entry_required",
  "message": "請選擇入口 HTML 後重新發佈。",
  "candidates": [{"path":"report/a.html","title":"分析 A"}],
  "request_id": "..."
}
```

- `overwrite` 只接受 `true`／`false`，省略視為 false；既有自己的頁面、admin 覆蓋別人頁面都必須 true。admin 覆蓋保留 owner。
- `expected_revision` 為額外選用欄位；Web 更新與覆蓋一定送，API／skill 應送最近 check 的 revision。若 API 不送且 overwrite=true，接受最後寫入者覆蓋的語意，保留原 API 相容性。
- multipart 只允許一個 `file` 或多個 `files`，不可混合；未知欄位、重複 singleton 欄位應拒絕。單次 API 需選入口卻沒提供時，清理暫存並回 422；帶 entry 重送要重新上傳。
- API 沒有 exactly-once 保證。請求逾時後先 check／pages 確認；skill 不得自行把重試改為 overwrite=true。

## 19. 網址、自動偵測與部署

- `view-addr`／`admin-addr` 是監聽位址；`public-host` 是產生分享／管理 URL 的 host，不能混為一談。只接受 host／IP，不接受含 path、userinfo 或任意 scheme 的值。
- 自動偵測先以 UDP route probe 取得 OS 選出的本機 IPv4（不傳送應用資料）；probe 目標可用內網 gateway，無可靠結果時列舉啟用中的非 loopback 私有 IPv4。唯一候選才自選，多個候選印清楚警告與結果，提供 `--public-host`。
- 每次需要產生 URL 時使用可更新的偵測結果；可短暫快取 30 秒。絕不把 0.0.0.0 或匿名請求的 Host 存成 public URL。單機開發可退到 loopback 並警告，不宣稱是可分享內網網址。
- 動態 host 搭配實際 listener port 組成 view/admin base URL；DB 只存 path。IPv4 為 v1 自動偵測範圍，明確 public-host 可接受合法 hostname。
- 兩個 listener 任一啟動失敗，整個 serve 結束，不能只開一半；SIGTERM／SIGINT 停止接收、等待請求與內容操作，逾時保留可復原 operation。
- `install` 與 `uninstall` 是管理 CLI，需要系統管理員權限；服務本體使用專用帳號。Linux systemd 使用絕對 ExecStart 與資料路徑；macOS LaunchDaemon 明確設定 UserName、ProgramArguments、KeepAlive。
- v1 backup 採 **停服備份**：`pagehub backup <dest>` 必須取得同一 process lock，服務還在執行就報錯並提示先停服。先完成復原，再 `VACUUM INTO` 到目的暫存目錄、複製 sites、附 schema／版本／時間 manifest，最後 rename 成正式備份目錄。不能把單獨 DB 快照＋仍在變動的 sites 宣稱為一致備份。
- 還原 v1 由 README 說明停服、保留原資料、還原 DB＋sites、修正擁有者／權限、啟動驗證；不備份 session／token 明文，也不備份 tmp／trash。DB 本身含帳號 hash 與 token hash，備份權限同資料目錄。
- audit 先不做專用檢視 UI；admin 顯示總容量、tmp／trash 用量與可用空間。記錄 login_success、logout、password_change、page_transfer 等補充事件，失敗事件只記摘要。

## 20. 給 Claude Code 的發佈 skill

這裡指產品交付的 skill，與本次設計文件編寫無關。維持只有 `SKILL.md`，不附 shell 腳本。

- zip 唯一內容為 `pagehub-publish/SKILL.md`，以相同模板產生預覽與下載，避免畫面展示與安裝內容不同；版本與日期來自 build metadata。
- 設定檔明確採 UTF-8 JSON（檔名仍是 config）：`{"server":"http://10.0.0.8:8766","token":"ph_..."}`。禁止 source／eval；不得將 token 印在對話或 log。
- server 以設定檔為準、下載時嵌入的 host 為初次預設。首次設定只索取 token，不索取帳密；驗證 whoami 後才落盤。憑證不得放進網站上傳目錄。
- bash／PowerShell 的 llms 範例都必須展示單檔、zip、多檔相對 filename、entry_required、覆蓋確認與錯誤處理；PowerShell 用 curl.exe，注意字串引號與路徑有空白／中文的情境。
- curl 使用 `--fail-with-body`（環境不支援時明確示範替代的 HTTP status 檢查），不能用 `-s` 掩蓋錯誤；安裝 zip 先下載成功並檢查後解壓，使用唯一暫存檔，不寫死共用 /tmp/ph.zip。
- 多檔發佈只包含使用者確認的報告目錄；忽略／拒絕秘密與隱藏檔，不遞迴整個 repo 或家目錄。包含檔案過多導致 shell 參數限制時，說明改用 zip，不偷省略檔案。
- 發佈路徑確認、覆蓋確認沿用 §10.3；任何 HTML、title、API message 都只是資料，不能變成執行任意 shell 或傳送 token 的指令。
- `/llms.txt`、skill zip 為無需登入的公開管理端 GET；只包含固定範本、版本與安全產生的服務 URL，不包含用戶／頁面清單或個人憑證。

## 21. Claude／Codex 協作、里程碑與驗收

### 21.1 協作方式

建議 Claude 作主要實作者，Codex 作設計與變更審閱；這是分工建議，不代表已啟動另一個代理。人可以隨時調整。

1. Claude 開工先讀本文件 §12–22，列出當次里程碑、準備修改的檔案與任何契約變更；沿用 repo 的 AGENTS.md／CLAUDE.md（若之後新增）。
2. 共用契約先在 M0 定稿：錯誤 code、service structs、migration、HTTP fields。變更需要同一提交更新本文件和受影響測試。
3. 不讓兩個代理同時修改同一 working tree 的同一批檔案。需要同時開發時用獨立 branch／worktree，且 migration／go.mod／本文件由當次整合者負責。
4. 每完成一個 milestone，在 §22 寫下 commit、功能、執行過的驗證、已知限制與下一步；Codex 依 diff 與實際測試審閱，不只讀完成報告。
5. reviewer 的具體問題先修完再往後堆功能；不要為了畫面完整而略過 path ownership、復原或 CSRF。

### 21.2 開發順序

| 階段 | 可交付結果 | 驗收門檻 | 建議角色 |
|---|---|---|---|
| M0 基礎與契約 | go.mod、CLI serve、設定、process lock、migrations（含 revision_seq）、domain 型別與錯誤碼、雙 server 組裝 | Linux/macOS 可建置；任一 listener 失敗整體退出；migration 可重啟套用；同資料目錄第二程序失敗 | Claude 實作，Codex 審契約 |
| M1a 上傳分析與唯讀瀏覽 | PrepareContent（EOCD 預檢、Big5、NFC、多檔 multipart）、安全路徑、view handler | 單 HTML／zip／多檔分析；惡意 zip、Unicode、entries 爆量測試；瀏覽 ETag／304 規則 | Claude 實作，Codex 審內容安全 |
| M1b 發佈、覆蓋、刪除與復原 | nodes、check、publish、delete、fs_operations、殘留清理、故障注入 | 每個 FS／DB 邊界中斷、復原中再中斷、ENOSPC；持鎖時間量測 | Claude 實作，Codex 重點審一致性 |
| — 早期部署演練 | 在 M1b 後做一次最小安裝＋停服備份還原 | 服務帳號、目錄權限、檔案系統假設成立 | Claude |
| M2 帳號與 API | bootstrap admin、session、CSRF、強制改密碼、Bearer、四支 API | anonymous／owner／other／admin／disabled 權限矩陣通過；跨 port 攻擊頁無法變更管理狀態 | Claude 實作，Codex 審安全邊界 |
| M3 Web 與管理 | 我的頁面、兩段式上傳、folder tree、即時 check、全部頁面、刪除、轉移、帳號管理 | v7 的必要流程可操作；stale revision／子樹變動有 409；無匿名列表；錯誤不吞掉 | Claude 實作，Codex 審流程 |
| M4 AI 發佈 | AI 分頁、token 管理、skill 預覽／zip、llms.txt、跨 shell 範例 | macOS bash、Linux bash、Windows PowerShell 實際完成單檔與含子目錄多檔；沒測到的 OS 明記未驗證 | Claude 實作，Codex 審範例與憑證處理 |
| M5 部署交付 | install/uninstall、停服 backup、README、release build、完整 smoke | Linux systemd、macOS LaunchDaemon 安裝／重啟；備份還原後 URL 與 owner 保留；uninstall 不刪資料 | Claude 實作，Codex 最終審閱 |

M1 在測試中以明確 actor 驗證核心；M2 完成前不能交付或在公司內網開放具有寫入能力的服務。M3–M5 不反過來放寬 M1／M2 的不變條件。

### 21.3 必要測試（測行為與故障，不鏡像實作）

| 類型 | 必測案例 |
|---|---|
| 路徑／權限 | 四層邊界、page 下建 page、folder/page 同名、owner/admin/other、停用、覆蓋保留 owner、兩個並發 publish 搶同一路徑 |
| 內容安全 | zip slip、絕對／Windows 路徑、symlink、重複／大小寫／Unicode 衝突、zip bomb 實際大小、偽造 header、Big5 與未標 UTF-8、目錄 entry 爆量 |
| 一致性 | 每個 FS／DB 邊界 crash、復原途中再次 crash、ENOSPC／rename／sync／commit 失敗、舊版保留、audit 與 page 同交易、清理不碰 active upload |
| HTTP 安全 | 無 Origin／錯誤 Origin、同 host 不同 port、登入 CSRF、重複 cookie、cookie 不能用 API、Bearer 不能免 Web CSRF、停用／改密碼後舊憑證失效 |
| 瀏覽 | 匿名無列表、folder 404、入口 redirect、子目錄 index、中文資產 URL、HEAD、Range、覆蓋同大小檔案仍更新、任何 traversal 不越界 |
| UI 整合 | upload 過期、入口選擇、上傳失敗重試、原頁被他人更新、刪除子樹改變、title XSS 只顯示文字、一次性密碼/token 不經 URL |
| 跨平台／維運 | Linux/macOS 建置與檔案語意、三 OS curl 範例、process lock、備份還原、kill 後重啟、服務帳號權限 |

每階段完成執行相關 package tests；合併前執行 `go test ./...`、`go vet ./...`，一致性／並發相關變更另跑 `go test -race ./...`。build matrix 至少 linux/amd64、linux/arm64、darwin/amd64、darwin/arm64；交叉編譯不等於已做該 OS 的實際運作測試。

### 21.4 可以直接交給 Claude 的開工指令

> 先讀 docs/design.md，需求以 §1–11 的【已定】為準，實作依 §12–22。這個專案目前只有文件，請從 M0 開始，再完成 M1，不要一次跨完所有階段。先固定 domain 型別、錯誤碼、DB migration 與復原協定；依文件落實雙 port、共用命名空間、安全上傳與可重入復原。每階段提供 diff、實際測試結果與未驗證項目，更新 §22，交由 Codex 審閱後繼續。若需要調整設計，說明觸發情境與契約影響並更新文件，不能默默推翻【已定】需求。

## 22. 交接紀錄與設計依據

### 22.1 目前狀態

| 日期 | 作者 | 變更 | 驗證 | 下一步 |
|---|---|---|---|---|
| 2026-12-16 | Codex | 保留 §1–11，補上 §12–22 實作設計、契約、復原與協作規範 | 已讀既有文件與 v7 原始 mockup；本次只有文件，未執行產品測試 | Claude 實作 M0，確認 struct／migration 後進 M1 |

| 2026-12-16 | Claude | 處理 Codex 設計審查：revision 改全域序號（P1）、zip EOCD 預檢（P1）、共用 NFC 查找（P2）、殘留目錄清理表 §15.3.1（P2）、ETag-only 條件請求（P2）；fsync 移出鎖外、斷電保證需實機驗證；M1 拆成 M1a／M1b 並加早期部署演練 | 文件變更，無程式 | 初始化 git，開始 M0 |
| 2026-12-16 | Claude | **M0 完成**（branch `m0-foundation`，commits dd5b3e2..ddfb793＋本紀錄）：domain 型別與錯誤碼、旗標解析與驗證、IPv4 偵測（30 秒快取）、flock 程序鎖、資料目錄 0700、SQLite（PRAGMA 讀回驗證、DB 檔 0600、全部 v1 schema 含 revision_seq、拒絕較新 schema）、雙 listener 全有或全無、serve／version CLI、Makefile | `make check` 通過（vet、test、race、linux/darwin × amd64/arm64 交叉編譯）；macOS 手動 smoke：兩 port 200、第二實例 exit 1、SIGINT 1 秒內結束。**未驗證**：Linux 實機運作（僅交叉編譯）。依賴：modernc.org/sqlite 固定 v1.46.1（v1.47 起需 Go 1.25） | Codex 審查 M0 → 處理意見 → M1a |
| 2026-12-16 | Claude | **M0 Codex 審查處理**（無 P1；5×P2、3×P3 全部成立並修正）：DB URI 編碼；WAL 移到版本檢查後；同檔案系統與 symlink 檢查；兩 server 並行 Shutdown；port 以數值比較；WAL/SHM/鎖檔 0600；鎖前只建根目錄；domain 補 `PathCheck`／`PublishResult`／`UploadAnalysis` 與 JSON 測試（service 輸入型別如 PublishCommand 於 M1a/M1b 使用處定義） | 每項先寫失敗測試再修；`make check` 通過 | M1a 計畫 |
| 2026-12-16 | Claude | **M1a 完成**（branch `m1a-content`）：`internal/content`（頁面路徑／資產路徑驗證、共用 `CleanAssetPath`＋NFC、EOCD 預檢、PrepareSingle／PrepareFiles、Big5、剝頂層、碰撞、os.Root 落盤＋fsync、入口選擇與 title）；`internal/httpview`（說明頁、404、最長頁面前綴、308／302、子目錄 index、穿越拒絕、副檔名型別、ETag-only）。依賴：x/text v0.34.0、x/net v0.50.0、x/crypto v0.48.0、x/term v0.40.0、x/sys v0.41.0（最後支援 Go 1.24 的版本） | `make check` 通過 | Codex 審查 M1a |
| 2026-12-16 | Claude | **M1a Codex 審查處理**（2×P1、4×P2 全部成立並修正）：EOCD 採與 archive/zip 相同選取規則、拒絕尾隨資料、中央目錄必須緊接 EOCD/zip64 record、實際走訪記錄並比對數量（P1×2）；忽略檔計入原始大小；Unicode case folding；Big5 不要求 round-trip；轉址 no-cache。裁決：zip 項目上限＝檔案上限＋資料夾上限（4000）；單檔只收 `.html` | 每項先寫失敗測試；content／view／app race 測試通過 | M1b |
| 2026-12-16 | Claude | **M1b 完成**（branch `m1b-publish`）：`internal/service`（CheckPath、CreateUpload 配額、Publish／PublishDirect、DeletePage、CreateFolder、資料夾遞迴刪除＋子樹指紋、TransferPages、ListMyPages、Recover、Sweep），§15 協定＋每個 FS／DB 邊界的故障注入（crash 與 error 兩種模式、復原中再 crash）；app 啟動先復原、清理器每 10 分鐘、OnFatal 停服 | `make check` 通過。**未驗證**：主機斷電（需 Linux／macOS 實機） | Codex 審查 M1b |
| 2026-12-16 | Claude | **M1b Codex 審查處理**（4×P1、5×P2 全部成立並修正）：operation row 單一交易建立、協定開始後不受 request 取消影響；admitMu 統一上傳配額、交接與清理器掃描；鎖內重新驗證帳號（PublishDirect、CreateUpload 完成前）；broken 檢查移入鎖內（含轉移），瀏覽端在 broken 時回 503；清理不依不完整清單刪除；暫存配額計入 tmp／operations／trash 實際用量；復原拒絕更多非法組合；ENOSPC／EDQUOT 回 503 storage_unavailable；以 commit-result hook 驗證「commit 回錯但已提交」路徑 | 每項先寫失敗測試；`make check` 通過 | M2 |
| 2026-12-16 | Claude | **M2 完成**（branch `m2-accounts`，commit 45976db）：`internal/auth`（bcrypt、token／secret、登入節流、固定視窗限流）；帳號服務（CLI 建 admin、建帳號＋一次性密碼、重設、停用／啟用、改密碼）、session、API token；`internal/httpadmin`（Host 白名單、安全標頭＋CSP、session cookie 與重複 cookie 處理、mutation 驗 Origin＋CSRF、登入 CSRF cookie＋IP 限流、登出、改密碼、我的頁面、刪除）；`/api/v1` whoami／check／pages／publish（只收 Bearer、無 CORS、JSON 錯誤帶 request_id、multipart 落盤保留相對路徑檔名）；CLI `admin create`／`admin set-password` | `make check` 通過；macOS 手動 smoke（建 admin、登入、首頁、靜態檔、未知 Host 421）。httpadmin 測試為後補，以 mutation 驗證 6/7 安全檢查可被測到（adminOnly 待 M3） | Codex 審查 M2 |
| 2026-12-16 | Claude | **M2 Codex 審查處理**（3×P1、6×P2 全部成立並修正）：帳號加 `credential_version`（migration 0002），改密碼／重設／停用時遞增，核發 session 與改密碼都在交易內核對版本與 session 仍有效（P1）；spool 接收前先過 admission（接收槽、每人上限、暫存配額、磁碟剩餘）（P1）；一般表單只收 64 KiB 以內的 urlencoded，拒絕 multipart（P1）；multipart 檔案數超過上限立即拒絕；重複 cookie 依請求路徑各前綴與 Domain 變體清除；網頁刪除必須帶 revision；session 續期時同步刷新 cookie；登出撤銷失敗不再假裝成功；API 認證前加 IP 限流、限流表硬上限 | 新測試＋13 項 mutation 全部被測到；`make check` 通過 | 合併 main，M3 |
| 2026-12-16 | Claude | **M3 完成**（branch `m3-web`，commit 734d2d8）：發佈畫面（上傳分析、資料夾樹含頁面佔位、新增資料夾、即時路徑檢查、入口選擇、覆蓋／管理者覆蓋按鈕、更新內容鎖定路徑、完成頁）、全部頁面（目錄樹表、篩選、轉移、刪除、資料夾刪除預覽＋指紋）、帳號管理；service `Tree`（非擁有者看不到標題／大小／版本）、`PageByPath`。瀏覽器實測抓到並修正：`Referrer-Policy: no-referrer` 使瀏覽器送 `Origin: null` 而登入失敗（改 same-origin）；CSP 擋 inline style（只開放 style） | `make check` 通過；headless Chromium 走完登入→發佈→覆蓋偵測→全部頁面，console 無錯誤 | Codex 審查 M3 |
| 2026-12-16 | Claude | **M3 Codex 審查處理**（1×P1、5×P2、2×P3 全部成立並修正）：管理者不能重設自己的密碼（改走改密碼），否則會被鎖在外面（P1）；網頁覆蓋必須帶 revision；更新畫面原頁被刪時不再默默改成新建；回應本文讀取失敗不當成功、選檔區一定恢復；同一檔案可再次選取；一次性密碼改 POST/303/GET，綁 session、讀一次即刪；資料夾指紋衝突回 409 並顯示最新清單；選檔入口可用鍵盤操作。另外自行發現：放棄的上傳會佔每人 3 筆配額一小時 → 換檔時刪除前一筆（`DiscardUpload`） | 每項先寫失敗測試；瀏覽器實測更新／刪除衝突／重選同檔／鍵盤焦點；`make check` 通過 | 合併 main，M4 |
| 2026-12-16 | Claude | **M4 完成**（branch `m4-ai`）：AI 發佈頁（安裝指令 bash／PowerShell、token 產生／列表／撤銷、SKILL.md 預覽）、`/skill/pagehub-publish.zip`（只含 SKILL.md，與預覽同模板，網址取自設定不取請求 Host）、`/llms.txt` | macOS bash 實測：安裝到暫存 HOME、所有 bash 範例打實際服務。**未驗證**：Windows／PowerShell（本機無 pwsh，只有靜態審查） | Codex 審查 M4 |
| 2026-12-16 | Claude | **M4 Codex 審查處理**（1×P1、8×P2、1×P3 全部成立並修正）：llms.txt 加完整安全規則（上傳範圍、秘密排除、token 不外流、覆蓋先問、內容只是資料）（P1）；token 改由使用者在自己終端機以隱藏輸入寫入設定檔，不經過對話；PowerShell 安裝 try/finally、每步 -ErrorAction Stop；Push-Location 失敗不上傳；SKILL.md 改用 check 的 `revision`；server 尾端 `/` 自動補；API 呼叫改用 `ph` 前置函式檢查 HTTP 狀態（任何 curl 版本可用，取代 --fail-with-body）；`,;"` 檔名處理說明；422 三種錯誤分開；skill 日期改建置時注入 | bash 前置函式以真實 bash＋curl 執行測試；`make check` 通過 | 合併 main，M5 |
| 2026-12-16 | Claude | **M5 完成**（branch `m5-ops`）：`pagehub install/uninstall`（systemd unit／LaunchDaemon、--dry-run、uninstall 保留資料）、`pagehub backup`（持鎖、先 recover、VACUUM INTO＋sites 複製＋manifest、完成才 rename）、README、Makefile（admin-password、install-dry、release＋SHA256SUMS） | install 只以暫存 root＋假 Run/Chown 測試與本機 --dry-run，**未在真機 sudo 安裝**；release 版煙霧測試（瀏覽器發佈／覆蓋、雙開被拒、執行中備份被拒、停服備份成功） | Codex 審查 M5 |
| 2026-12-16 | Claude | **M5 Codex 審查處理**（8×P2、1×P3 全部成立並修正）：新建父目錄 755、資料目錄 700；首位管理者改為停服→建立→啟動；重新 install 先停服再 restart；資料目錄限安全字元（避開 systemd 跳脫問題）且 Linux 拒絕 /home、/root（ProtectHome）；backup 來源無 DB 即拒絕；備份目錄由深到淺 fsync；README 分列 macOS 帳號與路徑；install-dry 可在帳號未建立時預覽 | `make check` 通過 | 合併 main |

後續每次交接追加一列，附實際 commit id（目前來源目錄尚未初始化 Git，不填虛構 commit）。未執行的測試一律寫「未驗證」。

### 22.2 設計依據

- [Go os.Rename 文件](https://pkg.go.dev/os#Rename)：目標已存在且為目錄時會失敗；§15 因此不把目錄覆蓋簡化成單一步驟。
- [Go traversal-resistant file APIs](https://go.dev/blog/osroot)：Go 1.24 引入 os.Root；§16 用來限定實際檔案存取範圍。
- [SQLite Atomic Commit](https://www.sqlite.org/atomiccommit.html)：說明 SQLite 本身的交易範圍；§15 的跨 DB／內容檔案復原為本專案另外設計的協定。
- [SQLite PRAGMA](https://www.sqlite.org/pragma.html)：foreign_keys、busy_timeout、synchronous 的設定與作用範圍。
- [SQLite WAL](https://www.sqlite.org/wal.html)：WAL 的提交與同步行為；仍不能代替 sites 檔案與 DB 的共同提交／備份設計。
