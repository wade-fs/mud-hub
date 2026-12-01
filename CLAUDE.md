# MudHub

Go 寫的 MUD 引擎，遊戲內容用類 LPC 腳本。一個 gateway 程序承載多個世界。
與使用者用**正體中文**溝通。

## 目錄

| 路徑 | 內容 |
|---|---|
| `mudos/` | Go 模組（`module mudos`）。**Go 指令要在這個目錄下執行** |
| `mudos/cmd/` | `mud`（多世界 gateway，正式部署用）、`fsmud`（單一世界，建出 `bin/mudhub`）、`platformctl`、`worldctl` |
| `mudos/driver/`、`mudos/evaluator/`、`mudos/parser/` | 引擎、efun、LPC 直譯器 |
| `mudos/internal/` | gateway、platform（帳號）、federation、manifest、repository 等 |
| `mudlib/common/` | 各世界共用的唯讀核心 |
| `mudlib/worlds/<id>/` | 世界內容：`forgotten-space`（遺忘的世界）、`formosa-saga`（源流福爾摩沙 / Formosa Saga）、`_template`。目錄名稱必須等於 manifest 的 `world_id` |
| `mudlib/tools/` | 世界工具（`new_world.py`、`validate_world.py`、稽核腳本） |
| `web/index.html` | 前端，兩種伺服器共用 |
| `testlib/` | 引擎核心 LPC 回歸測試 |
| `mudlib/worlds/fantasy-space/` | 狂想空間-新開放：舊版 `fs/` 搬入的第三個世界（world_id `fantasy-space`）。照舊版方式運作，manifest 的 `engine` 提供舊版直譯器選項，不疊上 `common` |

讀取順序是世界層 → `common`。`/data`、`/log` 先查 `-data` 指定的資料目錄，讀不到才退回世界層與 `common`。詳見 `docs/world-spec.md`。

## 建置與測試

```bash
make mud            # 多世界 gateway → bin/mud
make mudhub         # 單一世界 → bin/mudhub
make test-go        # Go 測試（含 -race）
make test-driver    # 引擎核心 LPC 測試（make test 相同），預設埠 28765
make test-worlds    # 所有世界的靜態檢查與 LPC 測試
make run-mud        # 本機啟動，http://localhost:8080
make dist           # Linux / Windows 發行檔；內容取自 HEAD
```

- 改 Go 或 `mudlib/common/` 後，跑 `make test-go`、`make test-driver` 和 `make test-worlds`。只改世界時跑 `make test-worlds`，或 `scripts/test-worlds.sh <id>`（先 `make mudhub`）。
- 世界專屬檢查放在 `mudlib/worlds/<id>/tests/check.sh`。
- 世界工具：`python3 mudlib/tools/validate_world.py <id>`，`audit_schema_usage.py` 用法相同。
- 測試不要用 8080 埠，使用者的伺服器可能正在執行，不要關閉它。
- 判斷測試結果要看指令的結束碼。接 `| tee` 會蓋掉失敗狀態。

## 部署

- **`make k8s` 等於直接上線。** 它會推送 `wadefs/mud-hub` 映像並向 `1li/k8s` 發 PR；只改 `tenants/wade/` 的 PR 通過檢查後會自動合併。執行前要先得到使用者同意。
- 唯一入口是 `https://mud.1li.tw`。限制：非 root、唯讀根檔案系統、一個 PVC 掛在 `/app/data`、記憶體上限 256Mi。
- 部署用的 repo 在 `~/src/Simba/k8s`（`K8S_DIR`）。`origin` 的 fetch 是 `1li/k8s`，push 是 `wade/k8s`。**remote URL 內含憑證，輸出時要遮蔽。**
- `Dockerfile.mud` 用 sed 比對 `web/index.html` 的 `<title>` 全文。改標題時要一起改。
- GitHub Actions（`.github/workflows/build.yml`）只在推送 `v*` 標籤或手動執行時觸發；推標籤會建立公開 Release。

## 瀏覽器線上編輯（Web IDE）

- 管理者在遊戲內用 `edit <路徑>` 開啟。指令、`ide_d`（檔案鎖）在 `mudlib/common`；關閉編輯器與離線都靠 `user.c` 的 `cleanup_editor()` 解鎖，覆寫 `user.c` 時要保留。
- 存檔寫入世界目錄。**正式環境是唯讀根檔案系統，目前無法存檔**；只在本機可用。

## 內容與版控規則

- 世界目錄只放世界運作需要的檔案（給玩家在遊戲內閱讀的文字也算）。小說原稿放在本儲存庫以外，不要加回來。
- 本機執行會在 `data/`、`log/` 產生檔案。**不要用 `git add -A` 或 `git add .`**，只加入指定的檔案。帳號檔與 `node.key` 不可提交。
- 提交與推送要等使用者要求。使用者目前直接提交到 `main`。
- 產品名稱是 **MudHub**（舊稱 MudScript）。刻意保留的舊識別字：federation 簽章前綴 `mudscript-federation-v1`，改了會讓不同版本無法互相驗章。

## 程式慣例

- `mudlib/worlds/` 下不以 `_`、`.` 開頭的目錄都會打包上線。
- 兩個世界相同、且只依賴 `common` 的程式放在 `mudlib/common`，不要在各世界各放一份。
- 各世界照自己的規則運作，不求一致。共用指令只顯示世界提供的資料，沒有的就不顯示；世界實作角色方法（例如 `query_status_entries()`，見 `docs/world-spec.md`）提供名稱與內容，不覆寫共用指令。指令需要某些世界可能沒有的系統時，實作 `query_available()`。
- 遊戲讀取的靜態檔放在 `mudlib/worlds/<id>/data/`，不要放頂層 `data/`（那裡是本機執行資料，映像與發行檔不打包）。
- 側欄面板與世界主題的規則見 `docs/world-spec.md`：`features` 只有明確設為 `false` 才隱藏面板；主題放 `web/theme/`。
- 房間覆寫 `look_room()` 時要呼叫 `::look_room()`，或自行推送場景資料，否則側欄不會更新。
- 玩家看得到的文字要支援多語系（`select_lang()`；`en`、`zh-TW`、`zh-CN`）。改語言或共用指令行為時，所有相關檔案一起改。
- 顯示顏色使用 `ansi.h` 與 `{r}` 這類標籤。
- 新增 efun 要寫進 `docs/README-efuns.md`。
- 任何新的、會執行 LPC 的 Go 進入點都要經過 `Driver.Exec`（每個世界一把執行鎖）。
- 腳本或世界內容決定的檔案路徑，要經由 `internal/confine` 存取，防止符號連結逃出根目錄。
- 遠端（federation）傳來的文字一律當純文字處理。
- 網頁顯示世界或玩家提供的值，用 `textContent` 或 `web/index.html` 的 `safeHTML` 樣板，不可直接組 `innerHTML`。上傳世界的 `write_raw` 只輸出文字（`DriverConfig.NoRawHTML`）。
- 匯入的世界視為受信任程式碼，沒有 sandbox（`docs/repository.md`）。

## 文件

`docs/world-spec.md`、`docs/platform-accounts.md`、`docs/federation.md`、`docs/repository.md` 描述現行行為。
玩家上傳世界的設計、階段與安全規則在 `docs/world-publishing.md`。瀏覽器線上編輯（Web IDE）已決定不再發展。
`docs/phase1`–`phase6` 是各階段的方案與實作紀錄。`GEMINI.md` 的路徑與指令已過時，以本檔為準。
