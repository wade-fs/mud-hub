# Phase 1：Multi-World 架構審查報告與最小修改方案

- 日期：2026-11-29
- 依據：`thinking.md` 第 7、8、11 節（任務 A、B、C）
- 範圍：僅 Phase 1。不含 Manifest 正式化、Federation Protocol v1、平台帳號。

## 0. 驗證環境

修改前於 Go 1.26.2 執行 `go test ./...` 與 `go test -race ./driver ./internal/...`，全部通過。
`thinking.md` 第 10 節「測試尚未完成」已過時。
但原有測試**未涵蓋**：P2P Node、背景迴圈 panic、`shutdown` efun、失控的 LPC 程式。

## 1. 任務 A：呼叫關係摘要（事實）

- `cmd/mud/main.go:main` → `gateway.LoadWorlds` → 每個 `worlds/*/manifest.json` 各一個 `driver.New` + `Start` → `Registry.Register`（忽略 `_`、`.` 開頭目錄）。
- `signaling.NewGatewayHub(reg)` → `bindRuntimeCallbacks` → `SetCallbacks`；之後 `setupGatewayP2P` 設定 `P2PSendChat`、`OnP2PMessage`。
- `HandleWS` → `Client.readLoop` → `hub.forward` → `Hub.Run`（單一 goroutine）→ `AttachSession` / `ProcessCommand` / `SaveWebFile`。
- 每個 Driver 另有 `runGameLoop`、`runCleanUpLoop` 兩個 goroutine。
- DriverRuntime 銷毀只有 `Registry.StopAll` → `Driver.Stop`（僅關閉背景迴圈）。
- Overlay：`driver/file.go` 的 `ReadLayers`（World 優先，其次 Common）、`ResolveWritePath`（只寫 World / Data / Log）。

## 2. 任務 B：審查表

| 項目 | 現況 | 問題 | 風險 | 建議 |
|---|---|---|---|---|
| World Registry | 有鎖、依 ID 排序、拒絕重複 ID | 任一世界載入失敗即 `StopAll` 並回傳錯誤；`world_id` 未驗證即用於組合 data 路徑；重複 ID 在 `Start` 之後才被拒 | 高 | 跳過失敗世界；啟動前驗證 ID |
| DriverRuntime | `safeRun` 保護 Gateway 進入點 | `loop.go` 的 heartbeat / callout / cleanup 與 `connection.go:writePump` 無 `recover`；`DetachSession` 不結束 `writePump`（每個 session 洩漏一個 goroutine） | 嚴重 | 逐物件 `recover`；結束 writePump |
| Driver 隔離 | Object table、clone 計數、排程、call stack 皆屬各 Driver | (1) `efun_system.go` 的 `shutdown` 呼叫 `os.Exit`。(2) LPC 無限遞迴造成 Go `fatal error: stack overflow`，`recover` 無法攔截（已實測重現）。(3) 無限迴圈無上限。(4) 全域 builtin `MUD_NAME="Fantasy Space"` 為各世界共用 | 嚴重 | shutdown 改走 hook；遞迴與迴圈上限 |
| Data 隔離 | `data/<world_id>`、log 分離，有 chroot 檢查 | `/data` 讀取會退回 World / Common 層；未處理 symlink | 低 | 延後 |
| Player Session | 每連線一個 `PlayerConnection`，切換世界時先 detach | username 來自 query string，無認證；`Driver.Stop` 不處理線上 session | 高（安全） | Phase 4 |
| WebSocket Routing | `select_world` / `leave_world` / `cmd` 依 `client.Runtime` 路由 | 所有世界的指令在 `Hub.Run` 單一 goroutine 內同步執行，一個世界的慢指令會卡住全部 | 高 | 每世界一個指令 worker |
| Federation Routing | 本機：`deliverChatToWorlds` 送全部世界 | 遠端：`setupGatewayP2P` 以 `runtimes[0].Driver()` 建 Node，`Node.broadcastToMUD` 只呼叫它 → 只進 `forgotten-space`。Node 也以第一個世界的 `mudlib_id` 註冊（混淆 Server 與 World 身分） | 高 | 統一扇出路徑；身分問題留 Phase 3 |
| Common Overlay | World 覆寫 Common，寫入不落到 Common，有測試 | Common 唯讀僅為語意（無 OS 層保護）；兩世界仍有重複 LPC | 低 | 維持 |

### 2.1 安全性發現（程式碼可確認）

- `CheckOrigin` 一律回傳 true；`?p2p=true` 由客戶端自行宣告。
- `peer-joined` 送給所有瀏覽器，暴露所有 client ID。
- `Hub.Run` 的 `default` 分支把任意類型訊息轉給任意 `To`：瀏覽器可把 `mud_html` 推進他人畫面。
- 瀏覽器送出的 `chat` 會進入所有世界的 `interstellar_d`，可注入舊 `fs_query|`、`dist_msg|` RPC。
  - 遠端原始碼寫檔載入已由 `FS_ALLOW_CODE_MIRROR=0` 關閉（`fs_d.c`）。
  - 但 `dist_d.c` 的 `handle_connect` → `handle_cmd` → `shadow_player.c:do_remote_cmd` 仍可讓遠端以影子角色執行指令。（靜態追蹤，未實際利用驗證。）
- `driver/init_hub.go` 內嵌一個 god 帳號與密碼雜湊。

## 3. 任務 C：最小修改方案

### 3.1 必須修正（Phase 1）

| 代號 | 修改 | 測試 |
|---|---|---|
| A | 遠端訊息與本機訊息走同一扇出路徑；`p2p.Node` 增加可選的 inbound callback（nil 時行為不變，`cmd/fsmud` 不受影響） | 遠端訊息抵達兩個世界 |
| B | heartbeat / callout / cleanup 逐次 `recover`；writePump 逐訊息 `recover`；session 結束時結束 writePump | 一個物件 panic，其他物件照常執行 |
| C | `Driver.OnShutdown` hook；為 nil 時維持 `os.Exit`；Gateway 一律**拒絕**（保守選擇，不停止任何世界） | 呼叫 `shutdown()` 後程序與兩世界仍在 |
| D | `LoadWorlds` 跳過失敗世界，全部失敗才回錯；驗證 `world_id` | 一個壞世界不影響另一個 |
| E | Hub 為每個世界建一個 FIFO worker；`Hub.Run` 不再直接執行 LPC | 世界 A 卡住時世界 B 仍回應 |
| F | 函式呼叫深度上限與單一迴圈迭代上限，超過回傳 LPC 錯誤 | 無限遞迴、無限迴圈回傳錯誤，程序存活 |
| H（追加） | 每世界執行鎖：`heart_beat` / `call_out` / `clean_up` 與玩家指令不再同時執行 | 排程與指令併發、鎖不跨世界 |
| G（部分緩解） | 非 P2P 客戶端的 `chat` 與任意轉送一律丟棄（WebUI 不使用這兩者） | 瀏覽器 chat 不進任何世界 |

### 3.2 可延後

- 節點認證、簽章、重播防護（Phase 3）。**G 不是安全邊界**：任何人仍可用 `?p2p=true` 繞過。公開部署前必須處理。
- 平台帳號、Origin 檢查、`peer-joined` 洩漏（Phase 4 / Phase 3）。
- `MUD_NAME` 全域值、`/data` 讀取退回、`init_hub.go` 帳號、`Driver.Stop` 的 session 清理、`log.Fatalf` 略過 `defer`。
- 完整的 eval cost 計費（F 只限制單一迴圈與遞迴深度；巢狀迴圈仍可能耗時很久，此時只有該世界受影響）。
- per-world OS process。記憶體耗盡仍會影響整個程序。

### 3.3 影響

- 資料結構：不改 manifest、不改存檔格式、不改 WebSocket 訊息格式。僅內部 Go 結構（`Client` 的 session、Hub worker、Driver hook）。
- H 的行為影響：同一世界內，耗時的指令會延後該世界的 heartbeat；陷在巢狀迴圈的世界，其 heartbeat 也會停止。其他世界不受此鎖影響。
- 現有兩個世界：不需修改 LPC。行為差異：遠端聊天現在兩個世界都收到；gateway 中管理員 `shutdown` 指令不再關閉伺服器；單一迴圈超過上限會被中止。

## 4. 實作結果

A 至 H 皆已實作。H 是第一輪實作後，依真實世界的 race 檢查結果追加。上方審查表描述的是**修改前**的狀態。

| 代號 | 主要檔案 | 測試 |
|---|---|---|
| A | `signaling/hub.go:DeliverRemoteChat`、`p2p/node.go:OnInboundChat`、`cmd/mud/main.go` | `TestRemoteAndLocalChatReachAllWorlds` |
| B | `driver/loop.go:runScheduled`、`driver/connection.go`（`deliver`、`Shutdown`） | `TestHeartBeatPanicIsContained`、`TestShutdownEndsWritePump` |
| C | `DriverConfig.OnShutdown`、`gateway/registry.go` | `TestShutdownHookReplacesProcessExit` |
| D | `gateway/registry.go:loadWorld` | `TestLoadWorldsSkipsBrokenWorlds`、`TestLoadWorldsFailsWhenNoneLoad` |
| E | `signaling/worker.go`（新增）、`hub.go`、`client.go` | `TestStuckWorldDoesNotBlockOtherWorld` |
| F | `evaluator/limits.go`（新增）、`driver/execute.go`、`driver/efun_helper.go` | `TestRunawayLPCDoesNotKillProcess` |
| G | `signaling/hub.go:mayRelay` | `TestBrowserClientCannotRelay` |
| H | `driver.Driver.Exec`（每世界執行鎖）：`loop.go:runScheduled`、`gateway/runtime.go:safeRun`、`p2p/node.go`、`cmd/fsmud` | `TestSchedulerAndCommandsAreSerialized`、`TestExecLockIsPerWorld` |

H 的規則：同一世界的 LPC 一次只有一條執行緒在跑；不同世界彼此平行。鎖只在進入 Driver 的最外層取得、不可重入；Hub goroutine 執行期間不取得此鎖。排程以「單次呼叫」為鎖定單位，指令可穿插其間。日後新增任何會執行 LPC 的進入點，都必須經過 `Exec`。`cmd/fsmud` 的遠端聊天改經 `hub.DeliverRemoteChat`，與本機聊天同一路徑。

實作中另外修正：`PlayerConnection.IsActive` 的 data race（改為 atomic；原本 `/api/worlds` 與 Hub 之間即存在，新 worker 讓 race detector 抓到）。

上限數值：單一進入點內函式呼叫深度 500、跨物件與閉包深度各 50、單一迴圈迭代 1,000,000。

兩個遞迴上限是**相乘**關係：交錯使用時，最壞情況仍可達數萬層 LPC 呼叫、佔用大量堆疊記憶體（先前以 1000 × 100 實測：不崩潰，但堆疊用量 256MB、耗時 24 秒，因此調低）。現行數值的混合遞迴情境已納入 `TestRunawayLPCDoesNotKillProcess`，在 Go 預設堆疊上限下通過。MudLib 若有超過 500 層的合法遞迴，會收到 LPC 錯誤。

### 4.1 驗證結果

- `go test -race -count=3 ./...` 全部通過。新增 `TestLPCDisconnectReturnsToLobbyAndAllowsReselect`、`TestSingleWorldHubSurvivesLPCDisconnect`、`TestP2PNodeSignalingStillRelayed`。
- 部署事實：三個 Dockerfile 都執行 `make mudscript`，其建置目標為 `cmd/fsmud`（單一世界，`signaling.NewHub`），**不是** `cmd/mud`。因此 B、F、G、H 與 E 的 worker 會影響現行部署；D 只用於 Gateway。C 在單一世界模式下維持原行為（`shutdown` 結束程序）。
- `go vet ./...` 僅剩既有的 `parser/parser.go:689: unreachable code`（未修改該檔）。
- 一次性端對端驗證（測試碼未納入 repo）：Gateway 模式的兩個真實世界，建立角色、`look`、`score`、`i`、`help`、移動、遠端聊天正常；單一世界模式（fsmud）建立角色、`look`、移動、遠端聊天正常。遊戲內 `quit` 回到登入畫面（不中斷連線）。沒有 RUNTIME ERROR，也未觸發任何上限。
- 開啟 `-race` 跑真實世界流程（兩種模式）：修改前 58 個警告、只做 A–G 時 61 個（`CallFunction` 並行寫入 `LastActivity`；`DetachSession` 與 `GetConnectionFromObject` 競爭 `pConn.Object`）。加入 H 之後連跑兩次皆為 **0 個**。race detector 只能偵測實際執行到的路徑，不等於證明沒有任何競爭。
- `TestSchedulerAndCommandsAreSerialized` 有效性：暫時拿掉執行鎖時該測試失敗並報 race；恢復後 `-count=5` 通過。
- Phase 1 第 7、8 項的整合測試：`TestTwoWorldsOneFailingDoesNotStopTheOther`（兩個真實 Driver 經 Gateway Hub 同時運行；alpha 依序發生物件內遞迴、跨物件遞迴、無限迴圈、`shutdown`、持續出錯的 `heart_beat`，每次之後兩個世界都仍回應）。使用測試用 LPC；真實 MudLib 的流程只做過上述一次性驗證。
- 另修正：節點註冊時 `Hub.Run` 阻塞寫入自己的 `forward` channel，佇列滿時會死結並連帶凍結正在廣播的世界。`TestNodeRegistrationDoesNotDeadlockFullHub` 在修正前失敗、修正後通過。
- 未驗證：實際連到遠端 Hub 的 P2P Node（只測了扇出路徑本身）、Docker 建置、瀏覽器中的 WebUI、各 mudlib 的 `cmd_tests`。

### 4.2 Phase 1 完成標準的現況

「一個世界的玩家活動、資料變更或錯誤，不應意外影響另一個世界」：審查中找到的跨世界影響路徑皆已處理並有測試。仍存在的是**同一 OS 程序的固有限制**（`thinking.md` 3.1 認定為現階段可接受的設計，9.7 要求不得誤稱為完整隔離）：

- 記憶體沒有各世界配額：單一世界大量配置記憶體仍可使整個程序 OOM。
- CPU 沒有各世界配額：巢狀迴圈或分支遞迴會長時間佔住**該世界**的執行鎖與一個 CPU 核心；其他世界仍會被 Go 排程執行，但可能變慢。該世界本身可能無回應直到程序重啟。
- 要消除以上兩項需 per-world OS process（`thinking.md` 列為未來演進）。目前 `WorldRuntime` 介面可保留這條路。
- 跨界聊天本身是刻意的跨世界通道。

### 4.3 實作中新發現（未處理）

- 解析器過於寬鬆：`void create( {{{` 不回報語法錯誤，物件照常載入。
- 第一位建立角色的玩家自動取得 god 權限；公開部署的新世界或清空 `data/` 後需注意。
- `go test ./...` 未涵蓋 LPC 層測試。

## 5. 結論：架構是否有根本性問題（`thinking.md` 第 8 節第 7 步）

**判斷：沒有需要推翻現有架構的根本性問題，可以保留「單一 Gateway 程序、每世界一個 Driver instance」。**

依據（事實）：各 Driver 的 object table、clone 計數、排程、資料與 log 路徑彼此獨立；找到的缺陷都能以局部修改處理（A–H），未更動 manifest、存檔格式、訊息格式或任何 LPC。

這是在 `thinking.md` 3.1 的前提下成立：它**不是** sandbox，也沒有資源配額（見 4.2）。若日後要執行不受信任的第三方世界（Phase 5 的 Clone / Deploy），需要重新評估 per-world process。安全性（節點認證、帳號、Origin）屬 Phase 3、4，不在本結論範圍。

建議第 8 節的順序項目 1–7 視為完成；是否進入 Phase 2 由專案擁有者決定。

### 5.1 程序紀錄

`thinking.md` 9.2 要求「經確認後再修改」。本次依 `/goal follow ./thinking.md to implement` 指令先行實作，實作前未另行取得確認。2026-11-29 專案擁有者事後確認：

- 認可修改內容（A–H 與 Hub 死結修正）並同意 commit。
- Phase 1 以 `thinking.md` 3.1 的單一程序設計為完成範圍；per-world process 留作未來工作。
