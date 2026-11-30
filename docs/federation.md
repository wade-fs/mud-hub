# MudHub Federation v1

不同伺服器透過 Hub 轉送簽章訊息。描述**目前已實作**的行為；程式在 `mudos/internal/federation`（協議）與 `mudos/internal/fedlink`（接到世界）。

**預設完全關閉。** 未設定旗標時，聊天指令只送達本機各世界。

## 1. 啟用

| 旗標（`cmd/mud` 與 `cmd/fsmud` 相同） | 說明 |
|---|---|
| `-federation-hub <host[:port],…>` | 在 `/federation` 提供 Hub。值是**其他伺服器連線網址中的主機名稱**，例如 `hub.example`（網址未寫埠號時此處也不寫） |
| `-federation-url <ws(s)://…/federation>` | 加入某個 Hub |
| `-federation-hub-id <指紋>` | 要求該 Hub 的金鑰指紋相符（建議） |
| `-node-key <路徑>` | 金鑰檔。預設：`cmd/fsmud` 為 `-data` 的上一層 `node.key`；`cmd/mud` 為 `<-data>/node.key` |
| `-federation-blocklist <檔案>` | Hub 用。禁止列出的節點加入；下次握手或心跳生效。檔案不存在代表沒有封鎖 |
| `-federation-hub-allow <檔案>` | Hub 用。**只**讓列出的節點加入，Hub 自己的節點一律允許。未設定時開放加入 |
| `-federation-receive-block <檔案>` | 本機忽略列出節點的聊天，並從 `federation_nodes` 隱藏。使用他人 Hub 時也有效 |
| `-federation-receive-allow <檔案>` | 本機**只**接收列出節點的聊天與資訊。要看到 Hub 伺服器自己的世界，需列出它的節點 ID |
| `-federation-name <名稱>` | 顯示名稱，預設為第一個世界的伺服器身分 |

只設 `-federation-hub` 時，Hub 伺服器會以 `127.0.0.1` 連回自己，本機世界即參與。若同時設了 `-federation-url`，則加入那個 Hub，而不是自己的。

```bash
# Hub（公開網址 https://hub.example，由反向代理提供 TLS）
./bin/mud -federation-hub hub.example
# 其他伺服器
./bin/mud -federation-url wss://hub.example/federation -federation-hub-id <Hub 啟動記錄中的節點 ID>
```

**每台伺服器需要自己的金鑰。** Hub 以新連線取代相同金鑰的舊連線，共用金鑰的伺服器會不斷互相踢下線。`cmd/fsmud` 的預設路徑取自資料目錄的上一層，因此共用同一個 data 父目錄的多台單一世界伺服器（例如同一台機器上的 `data/fs` 與 `data/forgotten-space`）**必須各自指定 `-node-key`**。

### 節點清單檔

每行一個完整的 node_id（64 個十六進位字元），`#` 之後為註解。清單**不得位於世界可存取的目錄內**（能寫清單就等於能授權節點）。修改後不需重啟，約 1 秒內重新讀取（依修改時間與大小判斷）。

| 清單 | 啟動時缺少或格式錯誤 | 執行中無法讀取或格式錯誤 |
|---|---|---|
| `-federation-hub-allow`、`-federation-receive-allow` | 拒絕啟動 | **拒絕所有節點**（Hub 自己除外），修好後恢復 |
| `-federation-receive-block` | 拒絕啟動 | 沿用上次成功讀到的內容。要解除封鎖請清空內容，不要刪檔 |
| `-federation-blocklist` | 不檢查格式（沿用 Phase 3 行為） | 檔案不存在視為沒有封鎖；其他讀取錯誤拒絕所有節點 |

接收端清單**只影響本機接收**：本機的廣播仍會經 Hub 送到被封鎖的節點。要阻止對方收到，須由 Hub 以清單拒絕它。

公開網路上請使用 `wss://`。舊的 `-hub` 旗標已停用（仍接受，只印警告）。

**金鑰**：首次啟用時產生（Ed25519，權限 0600）。啟動記錄會印出節點 ID。**遺失金鑰等於換身分**，請備份；容器部署必須放在持久化磁碟（預設位置在 `/app/data`）。金鑰路徑落在世界可存取的目錄內時拒絕啟動。

## 2. 安全模型

- `node_id` 是公鑰的 SHA-256。只有 `node_id` 經過認證；**伺服器名稱、世界名稱、玩家名稱都是對方自行宣告的**。畫面顯示 `玩家@伺服器名#ID前8碼/世界`。
- 簽章提供來源與完整性，**不加密**：Hub 看得到所有內容。收件節點自行重新驗證簽章、時效與重播。
- 收件節點信任 Hub 提供「誰在線上」與公鑰清單（指紋必須相符）。Hub 無法冒用既有 node_id，但可以丟棄、延遲訊息，或加入它自己產生的節點。
- **開放加入（預設）**：任何持有金鑰者都能連入，而金鑰可以任意產生。因此每節點速率限制與黑名單**擋不住刻意產生大量身分的攻擊者**；他最多能佔滿 `MaxNodes`（64）使他人無法加入，或用大量身分耗盡接收端總額度。接收端允許清單可擋住其訊息，Hub 允許清單可阻止其加入。節點 ID 要到簽章驗證後才確定，**未列入的連線仍會占用握手名額**。目前沒有以 IP 限制（反向代理後所有連線同一 IP）。
- 遠端文字只會被顯示。唯一進入 LPC 的函式是 `/secure/federation_d.c` 的 `receive_federation_chat`，所有欄位先移除控制與格式字元、控制標記，方括號改為全形並限制長度。世界可以覆寫該檔案；**覆寫者不得把參數當指令或物件路徑，且訊息必須以固定文字開頭**。

## 3. 協議

握手（JSON）：Hub 送 `challenge`（版本、nonce、Hub 公鑰、Hub 對 nonce 的簽章）→ 節點回 `hello`（簽章的宣告：版本、公鑰、nonce、**所連主機名稱**、顯示名稱）→ Hub 回 `welcome`。簽章綁定主機名稱，使惡意 Hub 無法轉送別人的挑戰來冒充節點。帶 `Origin` 的請求（瀏覽器）一律拒絕。

訊框：`{"envelope": base64, "signature": base64}`。簽章對象是 envelope 的原始位元組，並加上用途前綴。

```json
{ "version": 1, "message_id": "…", "timestamp": "…", "expires_at": "…",
  "from": { "node_id": "…", "world_id": "formosa-saga" },
  "to":   { "node_id": "*", "world_id": "*" },
  "type": "world.chat", "payload": { "sender": "…", "text": "…" } }
```

| 類型 | 發出者 | 狀態 |
|---|---|---|
| `world.chat` | 節點 | 已實作 |
| `world.info` | 節點 | 已實作。有新節點上線時廣播本機各世界的 ID 與名稱 |
| `node.online` / `node.offline` | 僅 Hub | 已實作 |
| `error` | 僅 Hub | 已實作 |
| `node.status` | 節點 | 已實作。各世界線上人數；有新節點上線時及每 60 秒廣播 |

| 限制 | 值 |
|---|---|
| 訊框大小 | 64 KiB |
| 有效時間 | 預設 2 分鐘，最長 5 分鐘；寄件者時鐘最多超前 5 分鐘。**落後超過訊息有效時間（2 分鐘）時訊息會被視為過期**，伺服器需校時 |
| Hub 對每節點速率 | 10 則/秒，突發 30；違規累計 100 次斷線 |
| 節點送出速率 | 8 則/秒，突發 20（整台伺服器共用） |
| 節點接收遠端聊天（每個遠端節點） | 5 則/秒，突發 15。先檢查此項，超速節點不消耗總額度 |
| 節點接收遠端聊天（總計） | 20 則/秒，突發 60。超過的訊息丟棄，每 10 秒彙總記錄 |
| 節點記住的其他節點數 | 256 |
| 聊天長度 | 內文 1000 字，名稱 64 字 |
| Hub 節點數／同時握手數 | 64／32 |
| 心跳 | 30 秒 ping，90 秒無回應斷線；寫入逾時 10 秒 |

傳送是**盡力而為**：沒有 ACK 與重送。佇列滿、超速、離線時訊息直接丟棄，不阻塞世界。

## 4. LPC

| 函式 | 說明 |
|---|---|
| `int federation_chat(string text)` | 以目前玩家身分送出（本機各世界與 Hub）。寄件者名稱由 Driver 取得。沒有目前玩家時回傳 0。回傳 1 只代表本機已受理，不保證遠端收到 |
| `mapping *federation_nodes()` | 在線的其他節點、其公告的世界與線上人數（皆為對方自行宣告）。不含被接收端清單擋下的節點 |
| `p2p_broadcast(...)` | **已停用，不做任何事** |

玩家指令：`fs <訊息>` 跨服聊天；`fsnodes`（`mudlib/common`）列出其他伺服器、世界與線上人數。其他伺服器送來的聊天（伺服器名、寄件者、內文）與 `fsnodes` 顯示的名稱，其中的 `$` 會換成全形 `＄`，顏色標記（如 `$HIR$`）因此失效；本機玩家的訊息不受影響。

## 5. 已移除的舊功能

舊跨服通道（`?p2p=true`、WebRTC、聊天字串協議）沒有認證，已移除。目前沒有 Direct P2P 與跨界旁觀（見 `phase6-cross-world-plan.md`）。因此**跨界移動（`fsgoto`）、遠端工作階段、跨服查詢與在線狀態不再運作**。`mudlib/common` 與 `mudlib/worlds/` 下的相關 LPC（`fs_d`、`ssh_d`、`dist_d`、`interstellar_d`、代理房間、影子角色及 `fsgoto` 等指令）已移除。舊版目錄 `fs/` 與 `testlib/` 不在範圍內，因此 `p2p_broadcast` 仍保留為不做任何事的 efun。升級後的伺服器與舊版伺服器無法互通。

## 6. 設計取捨

早期藍圖的下列項目沒有照原樣實作：

| 藍圖 | 現行做法 | 理由 |
|---|---|---|
| `node.register` / `node.heartbeat` / `node.list` | 簽章握手、`node.online` / `node.offline`（僅 Hub 可發）、`node.status`、`world.info` | 上下線由 Hub 依實際連線決定，節點不能自行宣告或偽造 |
| `chat.broadcast` / `chat.tell` | 只有 `world.chat` | 跨服私訊需要跨服玩家定址與收件者同意，目前沒有需求 |
| `session.*` | 不提供 | 遠端工作階段是舊通道最大的風險來源（遠端執行指令） |
| `node_identity.json` | `node.key` | 內容只有一把私鑰。改名會讓既有節點換掉身分 |
| 前端放在 `mudlib/common/web/static/` | `web/` | 前端屬於 gateway，不是世界內容。各世界只以 `web/theme/` 覆寫外觀 |
