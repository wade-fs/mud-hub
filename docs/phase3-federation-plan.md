# Phase 3：Federation Protocol v1 — 修改方案

- 日期：2026-11-29
- 狀態：已確認（見第 7 節），實作中。第 1 節描述**修改前**的狀態；第 2、6 節與第 7 節衝突時，以第 7 節為準
- 基準：分支 `phase1-multiworld-stabilization`
- 目標（`thinking.md`）：不同 Server 可以安全地互相通訊。第一階段只做 Hub Relay，不做 Direct P2P。

`thinking.md` 的 Envelope 範例註明「尚未定案」。本文件的格式是提案，需第 6 節的決定後才定案。

## 1. 現況（事實）

### 1.1 架構

- 節點（`internal/p2p/node.go`）以 `?p2p=true&username=<server_id>` 連到 Hub 的 `/ws`，與瀏覽器**同一個端點**。
- 現行 Hub 是 `cmd/fsmud`（`Dockerfile.hub`，本身也跑一個 fsmud 世界）。
- 部署與預設值：`Dockerfile.forgotten-space` 指向 `wss://hub.1li.tw/ws`；`cmd/fsmud` 的 `-hub` 預設為 `wss://wade-fs-fsmud-hub.hf.space/ws`；`cmd/mud` 預設 `none`。線上實際版本與連線情況本文件未查證。
- 訊息 `signaling.Message` 沒有版本、訊息 ID、時間、簽章。跨服內容全部是 `type:"chat"` 的字串。
- 舊 LPC 協議疊在聊天字串上：`fs_query|`、`fs_resp|`、`fs_presence|`、`fs_session|`、`dist_msg|`，由 `interstellar_d.c` 依前綴分派。

### 1.2 安全問題

| # | 問題 | 依據 | 確認方式 |
|---|---|---|---|
| **S0** | **未經認證即可把 HTML 注入指定玩家畫面（嚴重，現有問題）**。任何人以 `?p2p=true` 連線 → 由 `peer-joined` 取得每個瀏覽器的 ID → 送 `{type:"mud_html", to:<ID>}` → `web/index.html:appendRaw` 以 `innerHTML` 顯示。事件屬性（如 `<img onerror>`）可在玩家瀏覽器執行指令碼，進而以該玩家身分送出遊戲指令（含管理者）。其他瀏覽器端訊息類型（如 `edit_file`）同樣可偽造 | `hub.go` `default:` 分支與 `peer-joined`；`web/index.html:887-893` | 轉送以測試重現；指令碼執行依 `innerHTML` 行為推論，**未在瀏覽器實測**。只停止轉送**不足以修好**：見第 8 節 |
| S1 | **Hub 把節點訊息轉給所有瀏覽器**，包含未進入任何世界者。網頁會把 `chat` 內容顯示出來 | `hub.go` `case "chat"`：`peer.IsP2P \|\| id != msg.From` | 以測試重現（假節點送 `fs_session|…`，瀏覽器收到原文） |
| S2 | 任何人加上 `?p2p=true` 即成為節點，`username` 自行宣告 | `client.go:HandleWS` | 程式碼 |
| S3 | 遠端可建立工作階段並以訪客身分執行指令（**`fsmud`**；`forgotten-space` 已預設拒絕並有指令白名單）：`connect` 預設允許（原始碼註解「這裡預設允許」），`input` → `guest->do_remote_cmd` → `command()` | `ssh_d.c:receive_fs_session`、`guest.c` | 靜態追蹤，**未實際利用驗證** |
| S4 | `dist_msg` 的 `connect` → `cmd` 以影子角色執行指令 | `dist_d.c`、`shadow_player.c` | 靜態追蹤 |
| S5 | 所有訊息都是廣播，收件者只在接收端用字串過濾；session ID 對所有節點（及 S1 的瀏覽器）可見，可被冒用 | 同上 | S1 重現 + 程式碼 |
| S6 | `from` 欄位是訊息內容的一部分，任何節點可冒充任何伺服器；LPC `p2p_broadcast` 第二參數可任意指定 sender | `efun_p2p.go` | 程式碼 |
| S7 | WebSocket 沒有 `SetReadLimit`、沒有速率限制 | `client.go:readLoop` | 程式碼 |

Phase 1 的 `mayRelay` 只擋掉沒有宣告 `p2p=true` 的客戶端（S2 可繞過），**擋不住 S0**。S0 在 Phase 1 之前即存在。

### 1.3 可靠性問題（`node.go`，程式碼可確認）

- Ping goroutine 與 `writeLoop` 同時寫同一條 WebSocket（gorilla/websocket 不允許並行寫入）。
- `Signaler`、`ID` 跨 goroutine 讀寫沒有同步。
- `ticker.Stop()` 不關閉 channel，每次重連洩漏一個 goroutine。
- 沒有 `Stop()`；寫入沒有逾時。`Send` 滿（256）時 `p2p_broadcast` 會阻塞並佔住該世界的執行鎖。
- `Peers` 從不清除。
- `webrtc/config.go` 的 TURN 是佔位值（`turn.example.com`、`user`/`pass`）。

## 2. 設計提案

### 2.1 範圍

新套件 `internal/federation`，新端點 `/federation`，**與瀏覽器 `/ws` 完全分開**。只做 Hub Relay。

**提供 `/federation` 需明確開啟**（旗標 `-federation-hub`，預設關閉）。目前每台伺服器的 `/ws` 都兼作 Hub；若不設旗標，每台伺服器都會多一個公開端點。連往他人 Hub 用另一個旗標 `-federation-url`（預設空）。`cmd/mud` 與 `cmd/fsmud` 皆同。

### 2.2 節點身分與簽章

- 每台伺服器首次啟動產生 Ed25519 金鑰，存於世界資料目錄**之外**的伺服器層路徑（LPC 讀不到），權限 0600。單一世界模式的預設位置需避開該世界的 data 目錄。
- 旗標 `-node-key` 指定金鑰路徑。預設值：`cmd/fsmud` 為 `-data` 的上一層加 `node.key`（例：`-data /app/data/fsmud` → `/app/data/node.key`）；`cmd/mud` 為 `<-data>/node.key`（各世界資料在 `<-data>/<world_id>`，所以位於所有世界的 LPC chroot 之外）。容器的根檔案系統唯讀、只有 `/app/data` 是持久化可寫磁碟，因此預設值落在其中。啟動時若金鑰路徑落在任一世界的 DataPath / MudLibPath 內則拒絕。
- `node_id` = 公鑰指紋（自我認證，無法冒用他人 ID）。`server_id`（Phase 2 的伺服器身分）只是顯示名稱。
- 連線握手：Hub 送隨機 nonce，節點以私鑰簽章並附公鑰；Hub 依信任政策決定是否接受。
- 節點也必須認得 Hub：使用 `wss://`；可另外設定固定的 Hub 公鑰。

### 2.3 Envelope

傳輸格式：簽章對象是**原始位元組**，避免 JSON 正規化問題。

```json
{ "envelope": "<base64(envelope JSON bytes)>", "signature": "<base64>" }
```

```json
{
  "version": 1,
  "message_id": "uuid",
  "timestamp": "2026-11-29T12:00:00Z",
  "expires_at": "2026-11-29T12:00:30Z",
  "from": { "node_id": "…", "world_id": "fsmud" },
  "to":   { "node_id": "*", "world_id": "*" },
  "type": "world.chat",
  "payload": { "sender": "玩家名", "text": "哈囉" }
}
```

- Federation 連接 Server，World 由訊息指定（`thinking.md` 2.6）。
- Hub 驗證簽章，且 `from.node_id` 必須等於該連線握手的身分。**收件節點再驗一次簽章**，不必信任 Hub 不竄改內容。節點取得他人公鑰：`node.online` 訊息附公鑰，節點驗證其指紋等於 `node_id`。
- 指定 `to.node_id` 時 Hub 只轉給該節點。
- 簽章**不提供加密**：Hub 看得到所有內容。

### 2.4 保護機制

| 項目 | 提案值 |
|---|---|
| 重播防護 | 時間偏差 ±5 分鐘 + 保留期間內的 `message_id` 快取（有上限） |
| 有效期限 | `expires_at` 過期丟棄；最長 5 分鐘 |
| 誰檢查 | Hub **與收件節點都**檢查簽章、重播與期限；否則惡意 Hub 仍可重播已簽章的訊息 |
| 大小上限 | 整個 frame 64 KiB |
| 速率限制 | 每節點 token bucket（例：10 msg/s，突發 30）；超過則丟棄並回 `error`，持續超過則斷線 |
| 心跳／逾時 | 30 秒 ping，90 秒無回應斷線；所有寫入設逾時 |
| 傳送佇列 | 滿了丟棄並記錄，**永不阻塞世界** |
| 權限 | 節點只能送出訊息類型白名單；`node.*` 狀態中的上下線只能由 Hub 發出 |

第一版採**盡力傳送**：不做 ACK 與重送。聊天與狀態遺失可接受；需要可靠傳輸的類型出現時再加（`thinking.md` 9.5）。這與 `thinking.md` Phase 3「需要設計重送及 ACK」不同，需確認。

### 2.5 訊息類型

`node.online`、`node.offline`、`node.status`、`world.info`（manifest 的公開欄位，不含 `source`）、`world.chat`。

### 2.6 送進 LPC 的方式（關鍵）

**不可**把 `world.chat` 交給現行的 `receive_p2p_message`：`interstellar_d.c` 會依字串前綴分派舊協議，一則內容為 `fs_session|…` 的聊天就能走到 S3。

- 新增 hook：`/secure/federation_d.c` 的 `receive_federation_chat(string node_id, string server_name, string world_id, string sender, string text)`，放在 `common`，只做顯示，不解析指令。
- Driver 依型別呼叫固定函式；遠端不能指定呼叫哪個物件或函式。
- `text`、`sender` 移除控制字元並限制長度；確認不會被當成 HTML（`__RAW__`、`__JSON_MSG__` 前綴）或 UI JSON 解讀（網頁會把 `{…}` 形式的文字當 UI 資料）。
- 送出端：新 efun `federation_chat(text)`，sender 由 Driver 依目前玩家填入。

## 3. 實作步驟

| 步驟 | 內容 | 主要測試 |
|---|---|---|
| P3-0 | 止血：P2P 客戶端的**任何類型**訊息都不轉給瀏覽器（聊天只經由各世界的 LPC 顯示）；`peer-joined` / `peer-left` 只在節點之間傳送（網頁本來就忽略）；設定 `SetReadLimit` | S0、S1 的重現作為回歸測試 |
| P3-1 | `internal/federation`：envelope、簽章、驗證、重播快取、限制（純函式庫） | 竄改、錯誤金鑰、過期、重播、超大、版本不符 |
| P3-2 | Hub relay：`/federation`、握手、路由、上下線、速率限制 | 冒充被拒、單播只到目標、慢節點不拖累他人 |
| P3-3 | 節點客戶端：金鑰管理、重連、心跳、非阻塞佇列、`Stop()` | 重連、Hub 停機時世界不受影響、`-race` |
| P3-4 | LPC 整合：`federation_d.c`、`federation_chat`、`world.info` | 舊協議前綴只被當文字顯示；兩台真實伺服器經 Hub 互傳 |
| P3-5 | 舊通道處理（依決定 1）、規格文件、部署說明 | |

P3-0 與其他步驟無相依，可先單獨部署。**P3-0 要等你重新部署 Hub 與各伺服器後，才能保護到玩家**；`cmd/mud` 與 `cmd/fsmud` 的 `/ws` 都受 S0 影響。

P3-0 不能解決全部問題：節點仍未認證（S2–S6），偽裝節點仍可透過聊天走舊 LPC 協議（S3、S4）。

P3-0 的影響：Hub 上的瀏覽器仍會經由 Hub 自身世界的 `interstellar_d.c` 看到格式化後的跨服聊天；單純「看原始轉送」的行為消失。

## 4. 影響

- 資料結構：全新 Envelope；`signaling.Message` 保留給瀏覽器。新增伺服器金鑰檔（**遺失即換身分，需備份；容器部署需放在持久化磁碟**）。
- 兩個世界：新增跨服聊天路徑；舊跨服功能（跨界移動、遠端工作階段、分散物件）是否保留取決於決定 1。
- 部署：Hub 與節點需一起升級才能用新協議。部署由你執行，本階段不會操作任何遠端服務。

## 5. 不做

Direct P2P DataChannel（Phase 6）、端對端加密、平台帳號（Phase 4）、跨界移動與遠端指令、多 Hub 互連、ACK／重送（見 2.4）。

## 6. 待決定

1. **舊跨服通道。** `thinking.md` 第 5 節：不要求相容舊架構。
   - (a) 建議：預設關閉（旗標 `-legacy-p2p` 預設 false），涵蓋 `?p2p=true`、舊節點客戶端與整個 `p2p_broadcast` 舊路徑（含本機扇出）；程式與 LPC 暫不刪除。遊戲內 `fs` 聊天指令改用 `federation_chat`：送往本機各世界與（若已設定）Federation，只當文字顯示。本機扇出也要關閉，是因為目前本機玩家用 `fs` 指令輸入 `fs_session|…` 一樣會進入舊協議分派。**後果：跨界移動、`ssh` 類功能預設停止運作；尚未升級的節點無法連上新 Hub；`fs` 聊天保留，但在 P3-4 完成前的過渡期不可用舊路徑。**
   - (b) 直接移除舊 Go 通道與 WebRTC 程式。
   - (c) 並存且預設開啟：S2–S6 持續存在，新協議的安全性不能代表整個系統。
2. **信任政策**（Hub 接受哪些節點）。
   - (a) 建議：白名單。Hub 以設定檔列出允許的公鑰指紋；預設不接受任何節點。
   - (b) 開放加入：任何持有金鑰者可連（身分無法冒用，但任何人都能加入），靠速率限制與黑名單管理。
3. **Envelope 與簽章**：是否採 2.2、2.3（Ed25519、指紋為 `node_id`、簽原始位元組、盡力傳送不做 ACK／重送）。
4. **範圍**：P3-0 至 P3-5 全部；或只先做 P3-0。

## 7. 決定（2026-11-29）

1. 範圍：**P3-0 至 P3-5 全部**。
2. 舊跨服通道：**(b) 直接移除** Go 通道與 WebRTC 程式。2.1、6.1(a) 中的 `-legacy-p2p` 旗標因此不適用。
3. 信任政策：**(b) 開放加入**。持有金鑰即可連入；靠簽章（身分不可冒用）、速率限制與黑名單管理。2.2 握手中的「信任政策」即此。
4. Envelope 與簽章：**採用提案**，盡力傳送，不做 ACK 與重送。

開放加入代表任何人都能把文字送進世界，因此 2.6 的接收端清理是**唯一的內容信任邊界**。P3-4 必須有測試：含兩種控制標記與 `{…}` 介面資料的 `world.chat` 只會顯示為文字。

## 8. P3-0 結果

### 8.1 與方案的差異

方案原本只停止 Hub 轉送並限制訊息大小。實作中以真實 `fsmud` 世界測試發現**注入仍然成立**：節點送一則 `fs_session|…|*|connect|…` 聊天（不需任何 ID），遠端訪客名稱以 `__RAW__` 開頭，起始房間的玩家就收到 `mud_html`。本機玩家用跨服聊天指令也能做到。因此增加兩項：

- **輸出邊界**：`PlayerConnection.Send` 移除開頭的 `__RAW__` / `__JSON_MSG__`。只有 `write_raw` 與 Driver 內部控制訊息能產生它們。
- **輸入邊界**：`fs_session|`、`fs_query|`、`fs_resp|`、`fs_presence|`、`dist_msg|` 開頭的聊天不再進入 LPC（本機與遠端皆同）。這是把決定 2 的一部分提前：**部署 P3-0 後，跨界移動、遠端工作階段、跨服查詢與在線狀態即停止運作。** 一般跨服聊天不受影響。這也擋住經由舊分派組出 `{…}` 介面資料的路徑（`web/index.html:handleUIData` 的角色與任務欄位使用 `innerHTML`）。

另外：瀏覽器 WebSocket 單一訊息上限 1 MiB。

測試：`TestSelfDeclaredNodeCannotReachBrowsers`、`TestOversizedWebSocketMessageIsRejected`、`TestSendDefusesControlMarkers`、`TestChatCannotInjectThroughRealWorlds`（兩個真實世界）。第一個與最後一個在修正前失敗（最後一個僅 `fsmud` 失敗）。

### 8.2 仍然存在

- 控制標記仍是**混在文字裡傳遞**的設計；`write_raw` 的呼叫者必須自行確保內容可信（目前只有登入畫面使用）。
- 介面資料以「文字開頭是 `{`」辨識，`handleUIData` 部分欄位使用 `innerHTML`。**本機**玩家可控制、又能出現在這些欄位或輸出開頭的內容未稽核。
- 沒有稽核其他本機注入路徑。
- 節點仍未認證（S2）、訊息仍可冒充與全部廣播（S5、S6），直到 P3-2 至 P3-5。
- **要重新部署 Hub 與各伺服器後才有保護。**

## 9. 實作結果（P3-1 至 P3-5）

現行行為見 `docs/federation.md`。

| 步驟 | Commit |
|---|---|
| P3-0 止血 | `3e16b33a` |
| P3-1 Envelope、握手、保護機制 | `91ead9b7` |
| P3-2 Hub relay | `2d2851f8` |
| P3-3 節點客戶端 | `9d60d0f8` |
| 網頁指令連結注入修正（計畫外） | `7a7da8c1` |
| P3-4 LPC 整合與 P3-5 移除舊通道 | `36b927f4` |

### 9.1 與方案的差異

- `-federation-hub` 不是開關，值為 Hub 的公開主機名稱：握手簽章需綁定主機名稱，否則惡意 Hub 可轉送挑戰冒充節點。
- 增加以迴路位址的自我連線（只接受 Hub 自己的金鑰）。
- 開放加入沒有 2.2 所述的白名單；以黑名單、總節點數、握手數與速率限制取代。
- `node.status` 的內容是各世界線上人數（方案未指定內容）。
- `p2p_broadcast` 保留為**不做任何事**的 efun（舊腳本約三十處呼叫），而非刪除；舊 LPC 常駐程式未刪除。`p2p_send_direct`（原本就是空的）已刪除。
- 遠端文字的方括號改為全形：網頁把 `[標籤|指令]` 顯示為點擊即送出指令的連結。
- **計畫外漏洞**：`web/index.html:appendLook` 未跳脫引號即把指令放進 `onclick`，任何顯示給玩家的文字（含本機聊天）都能注入指令碼。以 Node 執行該函式確認並修正。
- P3-4 與 P3-5 合併為一個 commit：兩者改的是同一組介面。

### 9.2 驗證

- `go test -race -count=3 ./...`：除一個新測試的預期值寫法錯誤外全部通過；修正後 `./driver` 重跑 3 次通過。堆疊中的 `panic` 來自刻意觸發的 `TestHeartBeatPanicIsContained`。
- 端對端測試 `TestTwoServersChatThroughHub`：兩台真實世界伺服器經 Hub，以遊戲指令互傳。
- 部署映像（唯讀根檔案系統）：`Dockerfile.hub` 與 `Dockerfile.forgotten-space` 兩個容器經 Hub 互傳；金鑰寫在資料磁碟（0600），重啟後節點 ID 不變並重新連上；`docker stop` 以 exit code 0 結束。
- 內建 LPC 測試與 `e4ffcf1d` 的失敗清單相同（`forgotten-space` 25、`fsmud` 4 為既有失敗；新世界 58/58）。
- 未驗證：實際公開網路、TLS／反向代理、雲端部署、瀏覽器中的實際操作、根目錄 `Dockerfile`、大量節點下的負載。
- 沒有做獨立的安全審查。

### 9.3 收尾修正

- 補上 `node.status`（先前只保留類型）。
- 金鑰改為原子建立；同時首次啟動的程序讀取先建立的金鑰，不再失敗。共用 data 父目錄的伺服器仍須各自指定 `-node-key`。
- 單一世界模式不再依 `to.world_id` 過濾（其 runtime 以 `default` 註冊，指定真實 ID 的訊息原本會被丟棄）。

