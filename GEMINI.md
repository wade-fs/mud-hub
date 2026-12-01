# MudHub 專案指引

Go 寫的多世界 MUD 引擎，遊戲內容採用類 LPC 腳本，由單一 gateway 程序承載多個世界。
與使用者一律使用**正體中文**溝通。

## 目錄結構

| 路徑 | 說明 |
|---|---|
| `mudos/` | Go 模組（`module mudos`，Go 1.26.2）。**所有 `go` 指令都要在此目錄下執行** |
| `mudos/cmd/` | 執行檔進入點：`mud`（多世界 gateway，正式部署用）、`fsmud`（單一世界，建出 `bin/mudhub`）、`platformctl`（平台帳號管理）、`worldctl`（世界套件管理）、`test-fs` |
| `mudos/driver/` | 引擎核心、事件迴圈、物件管理、Overlay 檔案系統與 Efuns（`efun*.go`） |
| `mudos/lexer/`、`parser/`、`preprocessor/`、`ast/`、`object/`、`evaluator/`、`token/` | 類 LPC 直譯器管線 |
| `mudos/internal/` | `gateway`、`platform`（平台帳號）、`federation`、`manifest`、`repository`、`publish`、`confine`、`signaling`、`worldstore` 等內部套件 |
| `mudlib/common/` | 各世界共用的唯讀核心（`master.c`、`std/`、`cmds/`、`daemon/`、`secure/`、`include/`、`etc/`） |
| `mudlib/worlds/<id>/` | 各世界內容：`forgotten-space`（遺忘的世界）、`formosa-saga`（源流福爾摩沙 / Formosa Saga）、`_template`（範本）。目錄名稱必須等於 `manifest.json` 的 `world_id` |
| `mudlib/tools/` | 世界工具（`new_world.py`、`validate_world.py`、`audit_schema_usage.py`） |
| `web/index.html` | 統一 Web 前端（WebSocket），多世界與單一世界伺服器共用 |
| `testlib/` | 引擎核心 LPC 回歸測試 |
| `mudlib/worlds/fantasy-space/` | 狂想空間-新開放：舊版 `fs/` 搬入的第三個世界，照舊版方式運作（manifest 的 `engine` 提供舊版直譯器選項） |

### Overlay 讀取與寫入優先順序
- 讀取、`file_size`、`get_dir`、`load_object`、`inherit`：世界層（`World`） → 共用層（`Common`） → 內嵌層（`EmbeddedFS`）。
- 路徑位於 `/data` 或 `/log` 時：先查 `-data` 指定的資料目錄（`DataPath` / `LogPath`），找不到才退回世界層與 `common`。
- `#include`：世界層 → 共用層 → 內嵌層（不查 `DataPath` / `LogPath`）。
- 寫入：`/data` 寫入 `DataPath`，`/log` 寫入 `LogPath`，其餘寫入世界層；永不寫入 `common`。
- 覆寫以整個檔案為單位，詳見 `docs/world-spec.md`。

## 建置與測試

```bash
make mud            # 多世界 gateway → bin/mud
make mudhub         # 單一世界伺服器 → bin/mudhub
make platformctl    # 平台帳號管理工具 → bin/platformctl
make worldctl       # 世界套件管理工具 → bin/worldctl
make test-go        # Go 單元與 gateway 測試（含 -race）
make test-driver    # 引擎核心 LPC 回歸測試（等同 make test），預設埠 28765
make test-worlds    # 所有世界的靜態檢查、schema 稽核、LPC 測試與 tests/check.sh
make run-mud        # 本機啟動多世界伺服器，http://localhost:8080
make dist           # 打包 Linux (.tar.gz) / Windows (.zip) 發行檔；內容取自 HEAD
```

### 測試原則
- 修改 Go 程式碼或 `mudlib/common/` 後，必須執行：`make test-go`、`make test-driver`、`make test-worlds`。
- 僅修改特定世界時，執行 `make test-worlds`，或先 `make mudhub` 再執行 `scripts/test-worlds.sh <id>`。
- 世界專屬檢查放在 `mudlib/worlds/<id>/tests/check.sh`，會由 `scripts/test-worlds.sh` 一併執行。
- 世界靜態檢查工具：`python3 mudlib/tools/validate_world.py <id>` 與 `python3 mudlib/tools/audit_schema_usage.py <id>`。
- **測試禁止使用 8080 埠**（預設測試埠為 `28765`），使用者的本機伺服器可能正在運行，不可關閉它。
- 判斷測試成敗一律以指令結束碼（exit code）為準；避免在未啟用 `pipefail` 時串接 `| tee` 蓋掉失敗狀態。

## 部署

- **`make k8s` 等同於直接上線**：會建置並推送 `wadefs/mud-hub:latest` 映像至 Docker Hub，並向 `1li/k8s` 發送 PR；只改 `tenants/wade/` 的 PR 通過檢查後會自動合併。**執行前必須先獲得使用者明確同意。**
- 正式入口：`https://mud.1li.tw`（容器埠 `7860`）。執行限制：非 root（UID `10001`）、唯讀根檔案系統、單一 PVC 掛載於 `/app/data`、記憶體上限 `256Mi`。
- 部署用 K8s repo 位於 `~/src/Simba/k8s`（`K8S_DIR`），`origin` 的 fetch 為 `1li/k8s`、push 為 `wade/k8s`。**remote URL 內含憑證，輸出日誌或指令結果時務必遮蔽。**
- `Dockerfile.mud` 使用 `sed` 比對 `web/index.html` 的 `<title>MudHub Multi-World Platform</title>` 全文；修改標題時須同步更新 `Dockerfile.mud`。
- GitHub Actions（`.github/workflows/build.yml`）僅在推送 `v*` 標籤或手動觸發時執行；推標籤會建立公開 Release。

## 瀏覽器線上編輯（Web IDE）

- 管理者於遊戲內使用 `edit <路徑>` 開啟；相關指令與檔案鎖守護程式 `ide_d`（`mudlib/common/secure/ide_d.c`）位於 `mudlib/common/`。
- 關閉編輯器或玩家離線時皆透過 `user.c` 的 `cleanup_editor()` 解鎖，各世界覆寫 `user.c` 時必須保留該清理流程。
- 存檔會寫入世界目錄，**正式環境因唯讀根檔案系統而無法存檔**，僅本機開發可用；此功能已決定不再進一步發展。

## 內容與版控規則

- `mudlib/worlds/` 下不以 `_` 或 `.` 開頭的目錄都會整個打包進正式映像與發行檔；世界目錄只放世界運作所需的檔案（包含遊戲內供玩家閱讀的文字），小說原稿等外部素材放於本儲存庫之外，不可加入。
- 本機執行會在 `data/` 與 `log/` 產生檔案。**禁止使用 `git add -A` 或 `git add .`**，只加入明確指定的檔案；帳號檔與 `node.key` 絕不可提交。
- `git commit` 與 `git push` 須等待使用者明確要求（使用者目前直接提交於 `main`）。
- 產品名稱為 **MudHub**（舊稱 MudScript）。刻意保留的舊識別字：federation 簽章前綴 `mudscript-federation-v1`，不可更改，否則不同版本將無法互相驗章。

## 程式慣例與安全規範

### 架構與一致性
- 避免「頭痛醫頭」式的局部修補，優先維持整體架構乾淨與專案一致性。
- 兩個世界共用、且僅依賴 `common` 的程式應放在 `mudlib/common/`，不要在各世界重複維護。
- 各世界依自身規則運作，不強求一致。共用指令只顯示世界提供的資料，沒有的就不顯示；世界應實作角色方法（例如 `query_status_entries(int detail)`，見 `docs/world-spec.md`）提供名稱與內容，不要覆寫共用指令。若指令依賴特定系統，應實作 `query_available()`。
- 遊戲讀取的靜態資料檔放在 `mudlib/worlds/<id>/data/`，不要放在頂層 `data/`（頂層 `data/` 為本機執行資料，映像與發行檔皆不打包）。

### LPC 腳本與前端 UI
- 保持模組化並善用 `inherit`，避免龐大的單一檔案。
- 玩家可見文字須支援多語系（`select_lang()` / `_t()`，涵蓋 `en`、`zh-TW`、`zh-CN`）。修改語系或共用指令行為時，須同步更新所有相關房間、物件、NPC 與指令。
- 顯示顏色一律使用 `ansi.h` 與 `{r}` 類顏色標籤。
- 側欄面板與世界主題規則見 `docs/world-spec.md`：`features` 只有明確設為 `false` 才隱藏面板；世界主題置於 `web/theme/`。
- 房間覆寫 `look_room()` 時必須呼叫 `::look_room()`，或自行推送場景資料，否則側欄不會更新。
- 網頁顯示世界或玩家提供的資料時，必須使用 `textContent` 或 `web/index.html` 的 `safeHTML` 樣板，不可直接組裝 `innerHTML`。上傳世界的 `write_raw` 只輸出純文字（`DriverConfig.NoRawHTML`）。

### Go 驅動與安全邊界
- 遵循慣用 Go 風格（Effective Go），共享狀態使用 `sync.Mutex` 保護。
- 新增任何 Efun 時，必須同步記錄於 `docs/README-efuns.md`。
- 任何新的、會執行 LPC 的 Go 進入點都必須經過 `Driver.Exec`（每個世界持有一把執行鎖）。
- 凡由腳本或世界內容決定的檔案路徑，必須透過 `mudos/internal/confine` 存取，防止符號連結逃出根目錄。
- 來自遠端（federation）的文字一律視為純文字處理。
- 透過 `worldctl` 匯入的世界視為受信任程式碼，沒有 sandbox（見 `docs/repository.md`）。

## 關鍵檔案與文件

### 關鍵檔案
- `mudos/driver/driver.go`、`mudos/driver/efun.go`：引擎主迴圈、物件管理與 Efun 註冊
- `mudos/evaluator/evaluator.go`：LPC 直譯器核心求值邏輯
- `mudlib/common/master.c`：共用主控物件（啟動與安全檢查）
- `mudlib/common/std/object.c`、`mudlib/common/std/user.c`：LPC 基礎物件與玩家基底類別

### 現行文件
- `docs/world-spec.md`：World manifest、Overlay 優先順序、角色狀態清單、面板與主題規格
- `docs/platform-accounts.md`：平台帳號機制與 `platformctl`
- `docs/federation.md`：跨服通訊與安全模型
- `docs/repository.md`：世界套件與 `worldctl`
- `docs/world-publishing.md`：玩家上傳世界的設計、階段與安全規則
- `docs/README-efuns.md`：Efuns 完整參考
- `docs/README-lm.md`、`docs/README-emojis.md`：Light Minecraft 系統與 Emoji 說明
