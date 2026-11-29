# Phase 2：World Manifest 與生命週期 — 修改方案（待確認）

- 日期：2026-11-29
- 狀態：2026-11-29 經專案擁有者確認後實作中（決定見第 7 節）
- 基準：分支 `phase1-multiworld-stabilization`，commit `3ee224ee`
- 完成標準（`thinking.md`）：新增一個 World 不需要修改 Gateway 核心程式碼。

## 1. 現況

### 1.1 已經實作（程式碼或實測可確認）

- `gateway.LoadWorlds` 掃描 `worlds/*/manifest.json`。在暫存副本以 `new_world.py` 建立 `demo-world`，**不改任何 Go 程式即可載入**。就 Gateway 而言，完成標準已大致達成。
- Phase 1 已加入 `world_id` 字元驗證、重複 ID 拒絕、壞世界略過。
- Overlay 順序（`driver/file.go`）：讀取 `data|log` 專用路徑（僅 `/data`、`/log`）→ World → Common → EmbeddedFS；寫入只到 Data / Log / World。

### 1.2 Manifest 欄位實際使用處

| 欄位 | 使用者 |
|---|---|
| `world_id` | Go（Registry、data 路徑、URL）、`schema_d.c`、`cmd/fsmud` 的 data 路徑推導（**未驗證字元**） |
| `mudlib_id` | `system_d.c`（只在首次建立 `/data/system.o` 時採用）、Go `/api/worlds` |
| `name` | Go、`master.c`、`system_d.c` |
| `start_room` | `common/std/login.c` |
| `exclude_cmds` | `command_d.c` |
| `i18n_overrides` | `language_d.c`、Go `/api/worlds` |
| `features`、`rating`、`name_en`、`description` | Go `/api/worlds` |
| `chapters_dir`、`custom_fields` | `mudlib/tools` 的稽核工具 |

目前沒有：manifest 格式版本、World 版本、Driver 相容性、來源資訊。

### 1.3 發現的問題

1. **用範本建立的世界無法登入（嚴重，原有問題）。** `common/std/login.c` 以 `crypt(input, 0)` 比對密碼；`efun_string.go` 的 `crypt` 只在第二參數為字串時做比對，否則每次產生新的 bcrypt 雜湊。確認密碼必定不一致；依相同程式邏輯，回訪登入也必定失敗（此項未實測）。沒有看到錯誤訊息；推測是因為隨即 `destruct`，訊息送出前連線已停用（推論，未單獨驗證）。Phase 1 之前的版本實測行為相同。兩個正式世界各有自己的 `std/login.c`，所以不受影響。在暫存副本改三處後，註冊、移動、`score`、`help`、`quit` 正常。
2. `validate_world.py` 對上述無法登入的世界回報通過（只做靜態檢查）。
3. **`mudlib_id` 不穩定。** `fsmud/std/login.c` 讓第一位玩家命名伺服器，呼叫 `system_d->set_mudlib_name` 改寫 `/data/system.o` 的 `mudlib_id`；`cmd_rename_world.c`（兩個世界）也可改。之後 LPC 使用的 ID 與 manifest、`/api/worlds` 不一致。實質上它混合了「MudLib 身分」與「這台伺服器的跨服名稱」。
4. **`world_id` 的不可變性沒有保障。** 改掉 manifest 的 `world_id` 會靜默地換到新的空 data 目錄，舊角色資料看似消失。
5. `features` 在 Go 為 `map[string]bool`；任何非布林值會讓整個 manifest 解析失敗，該世界被略過。
6. ID 規則不一致：Go 允許大寫與 `.`，`new_world.py` 不允許。
7. **沒有卸載流程。** `Registry` 只有 `Register`；Hub 只在建構時綁定 callbacks；`Driver.Stop` 只停背景迴圈，不處理線上玩家；Hub 的世界 worker 不會結束；P2P 發送端只在啟動時設定。
8. **重新部署可能遺失玩家進度。** Go 程式沒有任何訊號處理（無 `signal.Notify`）。收到 SIGTERM 時程序直接結束，`net_dead` 不會執行；三個版本的 `std/user.c`（common 與兩個正式世界）的 `net_dead` 都會存檔，因此上次存檔後的變動可能遺失。（依程式推論，未在部署環境實測。）
9. 現行三個 Dockerfile 部署 `cmd/fsmud`，它不經過 `LoadWorlds`，只讀 manifest 的 `world_id`。

## 2. 方案

依序進行，每步可獨立審閱與 commit。

### P2-0 修正範本世界登入

- `common/std/login.c`：建立雜湊用 `crypt(pass)`，驗證用 `crypt(pass, saved) == saved`。
- 測試：以真實 `_template` 複製出世界，走「註冊 → 登出 → 重新登入 → 錯誤密碼被拒」。
- 影響：兩個正式世界覆寫了此檔，不受影響。
- 既有資料：用壞掉的流程無法建立帳號，不需遷移。

### P2-1 Manifest v1（涵蓋第 1、3、4、5、6、7 項）

新增 Go 套件 `internal/manifest`，`cmd/mud` 與 `cmd/fsmud` 共用解析與驗證。

```json
{
  "manifest_version": 1,
  "world_id": "forgotten-space",
  "mudlib_id": "forgotten.space",
  "version": "0.1.0",
  "name": "遺忘的世界",
  "start_room": "/d/village/square.c",
  "requires": { "driver_api": 1 },
  "source": {
    "world_id": "",
    "repository": "",
    "commit": ""
  }
}
```

| 欄位 | 規則 |
|---|---|
| `manifest_version` | 缺少 → 視為舊版：照常載入並記警告。大於支援值 → 拒絕 |
| `world_id` | v1 必填。統一規則 `^[a-z0-9][a-z0-9_-]{0,63}$`（採 `new_world.py` 現行較嚴格者；舊版 manifest 沿用現行寬鬆規則） |
| `mudlib_id` | 選填，預設同 `world_id`；表示 MudLib 的身分。規則 `^[a-z0-9][a-z0-9._-]{0,63}$`（允許 `.`，現有值 `forgotten.space`、`fantasy.space`） |
| `version` | v1 必填，`MAJOR.MINOR.PATCH` 格式檢查；本階段只顯示，不做比較邏輯 |
| `requires.driver_api` | 整數。Driver 定義常數 `DriverAPIVersion = 1`；要求值較大 → 拒絕載入並說明原因 |
| `source` | `source_world_id`、Repository URL、commit hash 的**預留欄位**，收在同一物件內。只解析與保存，不做任何 Git 操作 |
| `features` | 改為接受任意 JSON 值，`/api/worlds` 原樣輸出。`web/index.html` 只以 `textContent` 顯示值為真的鍵名，不受影響 |

- 未知欄位保留給 MudLib（LPC 直接讀 JSON），不拒絕。
- `source` 預設**不**由 `/api/worlds` 公開（Repository URL 可能含私人位址）。

### P2-2 穩定的 `world_id`（第 2 項）

- 首次載入時寫入 `data/<world_id>/.world.json`（`world_id`、`mudlib_id`、世界目錄名稱、建立時間）。
- 之後載入：紀錄的 `world_id` 與 manifest 不符 → 拒絕該世界。
- 偵測改名：同一世界目錄名稱在 data 根目錄下已有別的 `world_id` 紀錄 → 拒絕，錯誤訊息說明如何手動遷移。
- 限制：同時改目錄名與 `world_id` 偵測不到；本階段不做自動遷移。
- `cmd/fsmud`：`-data` 直接指向單一世界的目錄（例如 `/app/data/fsmud`），沒有可掃描的 data 根目錄，所以**只做「紀錄的 `world_id` 與 manifest 比對」，不做改名偵測**。未指定 `-data`、由 `world_id` 推導路徑時，改 `world_id` 仍會得到新的空目錄且偵測不到。
- 性質：`.world.json` 位於世界的 `/data` 內，god 權限或 `/secure/`、`/daemon/` 程式可以改寫。它是**防止設定錯誤的檢查，不是保證**。
- 既有的 `data/forgotten-space`、`data/fsmud` 沒有紀錄檔，首次載入時自動補上。

### P2-3 生命週期（第 8 項）

狀態：`loaded → running → stopping → stopped`。

- `Registry.Load(dir)`、`Registry.Unload(worldID)`；啟動流程改為逐一呼叫 `Load`。
- Hub 訂閱註冊與移除事件，動態綁定 callbacks。
- `Unload` 順序：停止接受新玩家 → 線上玩家依序 `DetachSession`（觸發 `net_dead`）並回到大廳 → 結束該世界 worker → `Driver.Stop` → 從 Registry 移除。
- `Driver.Stop` 之後不重用 instance；重新啟動等於重新 `Load`。
- **`cmd/mud` 與 `cmd/fsmud` 都處理 SIGINT / SIGTERM**：停止接受連線 → 逐一 `DetachSession`（觸發 `net_dead` 存檔）→ `Driver.Stop` → 結束，並設逾時上限。`cmd/fsmud` 是現行部署版本，這是 P2-3 最直接有用的部分。同時修掉 Phase 1 延後的 `log.Fatalf` 略過 `defer`。
- **本階段不提供遠端管理 API**：尚無平台認證（Phase 4），公開載入／卸載端點等同讓任何人關閉世界。
- 卡在巢狀迴圈的世界無法乾淨卸載：等待逾時後放棄該 instance 並記錄；其 goroutine 要到程序結束才會消失（單一程序的限制）。

### P2-4 Overlay 優先順序（第 9 項）

行為不改，只做兩件事：寫成規格文件；補測試固定現行順序（檔案讀取、目錄列舉合併、`#include`、`inherit`、寫入不落到 Common）。測試若發現各路徑順序不一致，先回報再決定是否修改。

### P2-5 範本與工具（第 10 項）

- `_template/manifest.json` 升為 v1。
- `new_world.py`：寫入 v1 欄位、`mudlib_id` 預設值。
- `validate_world.py`：依相同規則檢查 manifest。
- 兩個正式世界的 manifest 補上 `manifest_version`、`version`、`requires`（只加欄位）。
- Go 整合測試：實際執行 `_template` → 載入 → 註冊登入（即完成標準的自動驗證）。

## 3. 影響

- 資料結構：manifest 加欄位（向下相容）；每個 data 目錄新增 `.world.json`；存檔與 WebSocket 訊息格式不變。
- 現有兩個世界：除 manifest 加欄位外不改 LPC。
- 部署：P2-1 讓 `cmd/fsmud` 也做相容性檢查。**單一世界模式下，manifest 被拒絕代表伺服器無法啟動**（沒有其他世界可退）。舊版 manifest 只警告；沒有 manifest 的目錄（如 `testlib`）照舊可用。

## 4. 測試案例

| 步驟 | 案例 |
|---|---|
| P2-0 | 註冊、重新登入、錯誤密碼被拒、兩次密碼不同被拒 |
| P2-1 | 舊版可載入；版本過高拒絕；`driver_api` 過高拒絕；非法 `world_id`、`version` 拒絕；`features` 非布林可載入；未知欄位保留 |
| P2-2 | 首次寫入紀錄；改 `world_id` 被拒；既有 data 自動補紀錄 |
| P2-3 | 有玩家在線時卸載；卸載 A 不影響 B；卸載後再載入；SIGTERM；`-race` |
| P2-4 | World 覆寫 Common 的各讀取路徑一致 |
| P2-5 | 由範本建立的世界可載入並登入；`validate_world.py` 通過 |

## 5. 不做的事

Git 整合、Clone / Fork / Deploy（Phase 5）；Federation Envelope（Phase 3）；平台帳號與管理 API（Phase 4）；per-world process；版本相依解析。

## 6. 待決定

1. **範圍。** P2-0 至 P2-5 全部，或較小的子集。P2-0 是獨立的錯誤修正，不論選擇都排第一並單獨 commit。
2. **`mudlib_id` 的語意。** 建議：manifest 的 `mudlib_id` 固定不變，代表 MudLib；遊戲內可改的伺服器名稱另視為「跨服顯示名稱」。分離需要修改兩個世界的 LPC（`FS_MUDLIB_ID` 與舊跨服模組依賴現值），因此建議**本階段只在規格中界定、不改 LPC**，留到 Phase 3 定義節點身分時處理。
3. **生命週期範圍。**
   - (a) 建議：訊號關機 + 程式內 `Unload`。依 `thinking.md` 9.5，Phase 4、5 之前沒有任何東西會在執行期呼叫 `Load`。
   - (b) 完整執行期 `Load` / `Unload`，Hub 訂閱註冊與移除事件。
   - 選 (a) 時，第 2 節 P2-3 的 `Registry.Load` 只作為啟動流程使用，不做 Hub 事件訂閱。兩者都不提供遠端或遊戲內管理介面。
4. **工作目錄。** P2-1、P2-3 會改 `cmd/mud/main.go` 與 `cmd/fsmud/main.go`，兩檔仍有尚未提交的靜態網頁修改。預設做法：在目前分支每步一個 commit、不 push。

## 7. 決定（2026-11-29，專案擁有者確認）

1. 範圍：P2-0 至 P2-5 全部。
2. `mudlib_id`：**本階段就分離**（不採第 6 節的建議）。需修改 LPC。
3. 生命週期：(a) 訊號關機 + 程式內 `Unload`。
4. 提交：目前分支每步一個 commit，不 push；`main.go` 中使用者未提交的修改拆開、不提交。

## 8. 實作結果

目前行為的規格見 `docs/world-spec.md`。上方第 1 節描述的是**修改前**的狀態。

| 步驟 | Commit | 主要測試 |
|---|---|---|
| P2-0 範本世界登入 | `5ef656f4` | `TestTemplateWorldRegisterAndLogin` |
| P2-1 Manifest v1 | `5adceb6f` | `internal/manifest`、`TestCheckManifest` |
| P2-1 身分分離 | `6ad5cb93` | `TestMudlibIdentityIsSeparateFromServerIdentity` |
| P2-2 `world_id` 不可變 | `d19e2e6b` | `TestWorldIDIsImmutable`、`TestFailedWorldLeavesNoIdentityRecord` |
| P2-3 關機與卸載 | `7ce75d85` | `TestUnloadWorld…`、`TestShutdown…`、`TestServeSavesPlayersWhenSignalled` |
| P2-4 Overlay 規格 | `6f018014` | `TestOverlayPrecedenceAcrossAllReadPaths`、`TestIncludeDoesNotConsultDataPath` |
| P2-5 範本與工具 | `227a3343` | 範本測試改為實際執行 `new_world.py`；`TestPythonToolRulesMatch` |

另有兩個相關 commit：`8c086d77`（修正 Phase 1 引入的間歇性測試失敗）、`e17c6d8c`（專案擁有者的網頁整併修改，依其要求一併提交）。

### 8.1 與方案的差異

- 沒有實作明確的 `loaded → running → stopping → stopped` 狀態欄位：目前「在 Registry 中」即為執行中，移除即停止中或已停止，沒有程式需要查詢中間狀態。
- 沒有公開 `Registry.Load`，也沒有「卸載後再載入」測試：依決定 (a) 沒有執行期載入。
- 身分紀錄改為世界**成功啟動後**才寫入，避免啟動失敗的新世界被鎖住 `world_id`。
- `mudlib_id` 分離：保留 `FS_MUDLIB_ID` 巨集名稱，改指向伺服器身分，跨服協議內容不變。

### 8.2 驗證（最終 `HEAD`）

- `go test -race -count=3 ./...` 通過；`go vet` 僅剩既有的 `parser.go:689`。
- 兩個真實世界開 `-race` 跑遊玩流程（多世界與單一世界模式）：0 個 data race、0 個 RUNTIME ERROR。
- 以 `Dockerfile.hub` 建置的映像：玩家移動後 `docker stop`，0.3 秒內以 exit code 0 結束，存檔位置為移動後的房間。修改前的執行檔收到 SIGTERM 直接終止、不存檔。
- 提交網頁修改前：兩個執行檔與兩個 Dockerfile 映像的首頁皆正常回應。
- 各世界內建 LPC 測試（`MUD_TEST_MODE`，單一世界執行檔），與 `e4ffcf1d` 比對，失敗清單完全相同：`forgotten-space` 25 項、`fsmud` 4 項為**既有失敗**；`new_world.py` 建立的世界 58/58 通過。兩個 Overlay 測試組（含 `query_mudlib_id()` 斷言）30/30、34/34 通過。沒有觸發呼叫深度或迴圈上限。
- 根目錄 `Dockerfile` 使用的 `fs`（`-legacy`）與 `forgotten-space`：以本機執行檔啟動，首頁回應、有登入畫面、SIGTERM 正常結束（未建置該映像；本機執行時 `web/` 存在）。
- 未驗證：實際遠端 Hub、實際雲端部署、瀏覽器中的 WebUI 操作、根目錄 `Dockerfile` 映像、`Dockerfile.forgotten-space` 的 SIGTERM。

### 8.3 未處理

- 根目錄 `Dockerfile` 以 `start.sh` 啟動兩個伺服器：它不複製 `web/`；且 shell 腳本不轉送訊號給背景程序，因此該映像**得不到**關機存檔。
- 單一世界模式的 LPC `shutdown()` 仍直接結束程序，不經過存檔流程。
- `#include` 不查 DataPath / LogPath。
- 範本世界的 `score` 將玩家名稱顯示為「某個東西」。
- `fsmud/daemon/system_d.c` 看來沒有被載入（未刪除）。
