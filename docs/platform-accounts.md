# 平台帳號

描述**目前已實作**的行為。

平台只決定「是誰」。角色資料、角色權限與建角流程仍由各 World 決定。

## 啟用

**預設啟用。** 玩家需先註冊或登入平台帳號。以 `-platform-auth=false` 關閉後，各世界只使用自己的帳號密碼，平台沒有身分概念。`cmd/mud` 與 `cmd/fsmud` 選項相同：

| 選項 | 預設 | 說明 |
|---|---|---|
| `-platform-auth` | `true` | 要求平台帳號才能連線 |
| `-platform-accounts` | 見下 | 帳號檔路徑 |
| `-platform-registration` | `true` | 是否開放任何人註冊 |
| `-admins` | 空 | 管理者帳號名稱，逗號分隔。需搭配 `-platform-auth` |
| `-allowed-origins` | 空 | 除了與 `Host` 相同的來源外，另外允許的瀏覽器來源（例如 `https://play.example`） |

帳號檔預設位置：`cmd/mud` 為 `<-data>/platform/accounts.json`；`cmd/fsmud` 為 `<-data 的上一層>/platform/accounts.json`。沒有資料目錄時必須指定 `-platform-accounts`。帳號檔若位於任何世界可存取的目錄內，伺服器拒絕啟動。

## 管理者

1. 以管理工具建立帳號（密碼由標準輸入讀取）：
   ```sh
   platformctl -accounts <帳號檔> create <帳號>
   ```
   原始碼建置：`cd mudos && go run ./cmd/platformctl ...`。容器映像內為 `./bin/platformctl`，用 `docker exec -i` 執行。
2. 啟動時加上 `-admins <帳號>`。

`-admins` 列出的名稱不能自行註冊。進入支援的世界時角色為 `god`；自清單移除並重啟後，下次進入時降級並收回 `/` 寫入權限。

### 預設管理者 wade（容器映像）

映像的 `ENTRYPOINT` 是 `scripts/docker-entrypoint.sh`，每次啟動都會：

1. 若環境變數 `MUD_ADMIN_PASSWORD` 有值，建立帳號 `MUD_ADMIN_NAME`（預設 `wade`）；帳號已存在時維持原密碼，不覆寫。密碼須為 10 到 72 位元組。
2. 在 `CMD` 後附加 `-admins <MUD_ADMIN_NAME>`。這一步與密碼無關：沒有密碼時帳號不會被建立，但名稱仍被保留，不能被別人註冊。

`make k8s` 透過 `scripts/k8s-admin.sh` 處理密碼：從環境變數 `MUD_ADMIN_PASSWORD` 或檔案 `~/.config/mud-hub/admin-password`（`MUD_ADMIN_PASSWORD_FILE` 可改路徑）讀取，用 sops 加密成 `tenants/wade/mud-admin-secret.yaml`，並在 `mud.yaml` 加上取自該 Secret 的環境變數。Secret 已存在時不重寫，所以不會改變既有密碼；要換密碼用 `platformctl passwd`。k8s 的 `command` 會取代 `ENTRYPOINT`，只改 `args` 則保留入口程式。

本機：`make dev-admin` 建立 `data/platform/accounts.json` 的 wade 帳號（密碼從終端機輸入），`make run-mud` 以 `-admins wade` 啟動。

### 預設角色名稱

`mudlib/common/secure/default_names_d.c` 登記平台帳號對應的預設角色名稱（目前只有 `wade` → `菠蘿麵包`）。有登記的帳號進入內建世界時略過「暱稱」提問；`common` 登入（範本與新世界）直接用這個名稱建立角色。角色身分仍由 `-admins` 決定。

其他指令：`passwd`、`disable`、`enable`、`list`。停用或改密碼會撤銷工作階段，執行中的伺服器最多 10 秒後中斷該連線。

**「第一位玩家自動成為管理者」已移除**（`mudlib/common` 與 `mudlib/worlds/` 下的世界）。`-platform-auth=false` 時**沒有內建方式**產生第一位管理者。根目錄的舊版目錄（如 `testlib/`）仍會讓第一位玩家成為管理者。

## 舊版目錄

根目錄的舊版目錄不支援平台帳號；`mudlib/worlds/fantasy-space/`、`testlib/` 自帶的網頁沒有平台登入畫面，且優先於根目錄 `web/`。以 `cmd/fsmud`（`bin/mudhub`，必須指定 `-mudlib`）執行它們時要加 `-platform-auth=false`。根目錄 `Dockerfile` 與 Makefile 的 `run-fs`、`test-driver` 已加上。

## 帳號與工作階段

- 帳號名稱 `^[a-z0-9_]{3,32}$`；密碼 10 到 72 位元組，以 bcrypt 保存。平台帳號本身不收集 email，沒有自助找回密碼；建立遊戲角色時才需要 email 認證（見下節）。
- 帳號存於單一 JSON 檔（權限 0600，原子寫入，伺服器與 `platformctl` 可同時使用）。適合小型伺服器，上限 10,000 個帳號。**需持久化並備份。** 檔案損毀時操作會失敗，不會以空資料覆寫。
- 工作階段有效 7 天，只存於記憶體，**伺服器重啟後需重新登入**。每帳號最多 10 個。
- 登入失敗：同一帳號 5 分鐘內 5 次後暫時拒絕；另有全域速率限制。限制不依 IP，因此他人可以讓某帳號暫時無法登入，大量嘗試也會影響其他人登入。
- **一個帳號同時只有一條連線。** 新連線取代舊連線；舊連線的世界完成 `net_dead` 之前，新連線不能進入任何世界，超過 10 秒則拒絕並請使用者重試。此時輸入的指令不會保留。

## 建立角色的 email 認證

三個內建世界（以及用 `common/std/login.c` 的範本與新世界）建立**新角色**的流程相同：

1. 輸入 email，系統寄六位數認證碼到該信箱。
2. 回到遊戲貼上認證碼，通過後才開始建立角色（暱稱、密碼等）。
3. 角色存檔後登記「email → 角色」；一個 email 只能有一個角色，已登記的 email 在寄信前就會被拒絕。角色被刪除（`suicide`、`purge`）或退休時釋出登記。

規則：

- 比對前先正規化：小寫、去掉 `+標籤`，gmail 另外忽略位址中的點，所以 `a.b+x@gmail.com` 與 `ab@gmail.com` 是同一個信箱。
- 認證碼 15 分鐘有效、最多嘗試 5 次、同一地址 60 秒內不能重寄、每小時最多 5 封，全伺服器每小時最多 200 封。碼只存在記憶體。
- 對應表是各世界資料目錄下的 `email_index.json`（權限 0600），只存正規化後的雜湊。
- 保留名稱（目前是 `wade`，見「預設角色名稱」）只能用管理者信箱 `SUPER_ADMIN_EMAIL` 建立，而管理者信箱只能建立保留名稱的角色。檢查在認證碼通過之後，沒有信箱的人無法藉此探測。管理者信箱來自設定，不寫在原始碼。
- fantasy-space 原本的「填 email」一步已刪除，email 取自認證結果。
- 舊角色與已登入的玩家不受影響，只有建立新角色需要認證。

設定（`cmd/mud`）：

| 項目 | 說明 |
|---|---|
| `-env-file <路徑>` | 讀取 `.env`，預設 `.env`（已在 `.gitignore`）。鍵：`SMTP_HOST`、`SMTP_PORT`、`SMTP_USER`、`SMTP_PASS`、`SMTP_SECURE`（`true` 為隱含 TLS，否則 STARTTLS）、`SUPER_ADMIN_EMAIL`，可選 `MAIL_FROM`、`MAIL_FROM_NAME`。同名環境變數優先。 |
| `-email-dev` | 不寄信，把認證碼印在伺服器記錄。**只供本機開發。** |
| `MUD_TEST_MODE=1`（`cmd/fsmud`） | 使用記憶體信箱，管理者信箱為 `admin@example.test`，LPC 測試用 `email_test_code()` 取碼。 |

**沒有設定寄信方式時，新角色無法建立**（失敗即關閉）；既有角色照常登入。

部署：`make k8s` 的 `scripts/k8s-mail.sh` 從 `.env`（或 `MUD_MAIL_ENV_FILE`）建立以 sops 加密的 `tenants/wade/mud-mail-secret.yaml`（Secret `mud-mail`），並在 `mud.yaml` 以 `envFrom` 帶入。Secret 已存在時不重寫，`MUD_MAIL_FORCE=1` 才會覆寫；沒有 `.env` 也沒有既有 Secret 時略過並警告。efun 說明見 [README-efuns.md](README-efuns.md)。

## HTTP API

寫入端點為 `POST`，內容類型必須是 `application/json`，且通過來源檢查。

| 路徑 | 內容 |
|---|---|
| `/api/auth/register`、`/api/auth/login` | `{"name","password"}` |
| `/api/auth/logout` | `{}` |
| `/api/auth/password` | `{"old_password","new_password"}`（網頁尚無此介面） |
| `/api/auth/me` | `GET`；未登入回 401。未啟用平台認證時此路徑不存在（404） |

工作階段以 `mud_session` Cookie 傳遞（`HttpOnly`、`SameSite=Strict`；連線為 TLS 或帶有 `X-Forwarded-Proto: https` 時加上 `Secure`）。`/ws` 需要這個 Cookie。

## 世界整合

世界在 manifest 宣告 `features.platform_auth: true` 才會收到平台身分；否則平台登入後仍顯示該世界自己的登入畫面。

| efun | 說明 |
|---|---|
| `string query_platform_account()` | 帳號 ID；未啟用、世界不支援或未認證時為 `""` |
| `string query_platform_name()` | 帳號名稱 |
| `int query_platform_admin()` | 是否列於 `-admins` |
| `string query_platform_character()` | 此帳號在本世界綁定的角色 ID |
| `int bind_platform_character(string id)` | 綁定角色；角色已屬他人或帳號在本世界已有其他角色時回傳 0 |

身分由伺服器在 `logon` 前綁定到連線，腳本無法修改；腳本也無法指定其他世界。這些 efun 依目前玩家判斷身分。能寫入 LPC 的 `wizard` 屬受信任角色。

`mudlib/common` 提供 `claim_platform_character()`：回傳已綁定的角色，否則以帳號名稱挑一個**沒有既有存檔**的 ID 並綁定（衝突時加 `_2`、`_3`…）。因此**以世界密碼建立的舊角色不會被接手**，也沒有認領流程；要使用舊角色需以 `-platform-auth=false` 啟動。平台建立的角色沒有世界密碼，停用平台認證後無法登入。

「帳號 → 世界 → 角色」對應以 `world_id` 為鍵存在帳號檔。只刪除世界的角色存檔時，對應仍在，下次以同一角色 ID 重新建角。

## 部署注意事項

- **來源檢查一律啟用**，與 `-platform-auth` 無關。反向代理若改寫 `Host`，瀏覽器連線會收到 403，需設定 `-allowed-origins`。
- 公開部署需要 TLS；代理需傳遞 `X-Forwarded-Proto`，Cookie 才會帶 `Secure`。此標頭僅用於決定 `Secure` 屬性。
- 帳號檔要放在持久化磁碟上（容器為 `/app/data` volume）。
