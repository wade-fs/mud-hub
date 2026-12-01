# World Repository

描述**目前已實作**的行為。設計脈絡見 `phase5-repository-plan.md`。

用 `worldctl` 從 Git 儲存庫部署世界。**只能在伺服器主機上執行**，遊戲內與網頁沒有匯入介面。

## 信任模型

**部署的世界是受信任程式碼，等同在伺服器上安裝軟體。部署前請自行審閱內容。** 匯入檢查只限制內容的形式，不檢查程式做什麼。

目前沒有隔離，惡意或有錯誤的世界可以：

- 在玩家瀏覽器執行 JavaScript（`write_raw` 的內容以 `innerHTML` 插入，沒有 CSP）。它能沿用目前連線切換到其他世界並以玩家身分下指令；玩家若是管理者，等於取得其他世界的管理權，也能以管理者身分呼叫下架與恢復上架等 API。用 `worldctl` 部署的世界視同內建世界，適用這一條；玩家在網頁上傳的世界不適用（`write_raw` 只輸出文字，見 `world-publishing.md`）。
- 顯示假的密碼提示，騙取平台密碼。
- 耗用整個伺服器程序的 CPU 與記憶體（所有世界在同一程序）。
- 若宣告 `features.platform_auth`，取得玩家的平台帳號 ID 與名稱。

世界腳本經由檔案指令只能存取自己的世界、`common`、資料與記錄目錄（符號連結無法越界），但這**不是 sandbox**。

## 指令

```sh
cd mudos && go build -o ../bin/worldctl ./cmd/worldctl && cd ..

bin/worldctl check <目錄>
bin/worldctl deploy [-id <ID>] -ref <分支|標籤|commit> [-subdir <路徑>] <儲存庫>
bin/worldctl status <ID>
bin/worldctl update -ref <ref> <ID>
```

`-worlds`（預設 `mudlib/worlds`）、`-data`（預設 `data`）要與伺服器相同；平台帳號檔不在預設位置時加 `-accounts`。`deploy` 與 `update` 會列出摘要並要求輸入 `yes`（`-yes` 略過）。

**部署或更新後需重新啟動伺服器。更新前請先停止伺服器**：工具不會偵測伺服器是否在執行，執行中替換目錄會讓之後載入的檔案來自新版本。

## deploy 與 update

`deploy` 用來部署**尚未存在**的世界，預設沿用來源的 `world_id`（`-id` 可指定其他 ID）。已部署的世界用 `update`。下列任一情況 `deploy` 會拒絕該 ID：世界目錄或某個世界的 `world_id` 已使用、`<data>/<ID>` 存在、有部署紀錄、有平台帳號在此 ID 綁定過角色。`platform`、`worlds` 為保留名稱。因此新部署的世界不會繼承舊的存檔或角色。玩家在伺服器執行中上傳世界是另一條路徑，見 `world-publishing.md`。

部署出的世界：

- `manifest.json` 的 `world_id` 改為新 ID，`mudlib_id` 保持來源值（跨服聊天中未命名的伺服器名稱可能因此相同；來源世界以 `world_id` 區分），`source` 記錄來源 `world_id`、儲存庫位址與完整 commit。其他欄位保留（排版與欄位順序會改變）。
- 目錄內沒有 `.git`。
- 部署紀錄（含各檔案雜湊）在 `<worlds>/.deployments/<ID>.json`，位於世界目錄之外。

## 更新

- 只從紀錄中的同一儲存庫與子目錄取得，且來源的 `world_id` 必須相同。
- 世界有任何本機新增、修改或刪除（**包含 Web IDE 編輯**）時拒絕。工具不做合併：要保留修改請先帶回來源儲存庫。
- 舊版本移到 `<worlds>/.backups/`。**備份不會自動清除。**
- `<data>/<ID>/` 不會變動。工具不檢查新版本能否讀取既有存檔。
- 要退回舊版，用舊的 commit 執行 `update`。

## 匯入規則

- 位址：`https://`、`ssh://`、`user@host:path`、本機路徑或 `file://`。其他協定拒絕。位址不得含密碼（`https` 也不得含帳號）；認證使用主機的 Git 與 SSH 設定，需要互動輸入時直接失敗。
- 拒絕符號連結（包含指向儲存庫內部者）、子模組、`.git` 路徑與含控制字元的檔名。
- 拒絕運行資料：`log/`、`data/user/`、`data/backup/`、`data/` 下的 `.o`（`.gitkeep` 例外）。
- 上限：20,000 個檔案、單檔 20 MB、總計 500 MB。**儲存庫本身的下載大小沒有上限。**
- 需要 `manifest_version`，且 `requires.driver_api` 與本伺服器相容。
- 檔案直接從 Git 物件讀出，`.gitattributes` 的過濾器與匯出設定不生效；Git LFS 內容不會下載。

## 限制

- 不提供 Commit、Push、Fork：作者在自己的工作目錄使用 `git`。
- 沒有熱重載、相依套件、版本範圍比較或自動更新。
- 容器映像不含 `worldctl`（現有映像以唯讀根檔案系統執行單一世界）。
- 工具被強制中止時可能留下 `<worlds>/.worldctl.lock` 與 `<worlds>/.staging/`，確認沒有其他程序後可刪除。更新途中中止時，舊版本可能只在 `.backups/`。
