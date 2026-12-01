# MudHub: Multi-World MUD Engine

[English](README.md) | [正體中文]

---

MudHub 是一個基於 Go 語言實作的高效能 MUD (Multi-User Dungeon) 引擎，結合了傳統 LPC 腳本語言的彈性與現代 Web 技術。它不僅僅是一個直譯器，更是一個完整的虛擬世界伺服器。

### 🚀 核心特色

- **強大的 LPC 直譯器**：專為 LPC 語法最佳化的直譯器，支援多重繼承、複雜巨集展開（含參數巨集）、以及 LPC 風格的陣列/字串切片語法 `[start..end]`。移除所有非 LPC 相關元素以確保核心精簡高效。
- **輕量創界 (LM) 系統**：內建沙盒世界系統，支援 2D 畫布渲染、即時方塊互動（挖掘/放置）以及 **Emoji 世界建構**。您可以直接透過文字字串或檔案匯入複雜的地形與 NPC 配置。詳見 [**LM 系統手冊**](docs/README-lm.md)。
- **混合式檔案系統 (Hybrid FS)**：支援將整個 `mudlib` 嵌入執行檔中，實現「單一檔案分發」，同時保留外部磁碟覆蓋機制，支援熱更新與開發調試。
- **現代化 Web 介面**：內建基於 WebSocket 的網頁前端，支援點擊式互動、自動 ID 標註、以及小地圖顯示。
- **高效能 NPC 系統**：實作了智慧型心跳（有人才跳動）、多種族屬性加成、以及基於話題的 `ask` 詢問對話系統。
- **安全防護**：全自動 HTML Sanitization，徹底杜絕 XSS 攻擊，並具備並發安全的環境變數管理。

### 🛠️ 技術棧

- **Backend**: Go 1.26.2 (使用 `embed` 資源封裝)
- **Frontend**: Vanilla JS / HTML5 / CSS Grid (具備終端機與 UI 雙模式)
- **Scripting**: LPC-like 腳本 (位於 `/mudlib`)
- **Protocol**: WebSocket & WebRTC (信令伺服器支援)

### 📦 編譯與版本選項

執行檔不內嵌任何資源，執行時需要磁碟上的 `mudlib/` 與 `web/`。

| 目標 | 說明 | 執行檔名稱 |
| :--- | :--- | :--- |
| `make mud` | **多世界 Gateway**：一個程序提供 `mudlib/worlds/` 下的所有世界。 | `mud` |
| `make mudhub` | **單一世界伺服器**：以 `-mudlib` 指定世界。 | `mudhub` |
| `make platformctl` | 平台帳號管理工具。 | `platformctl` |
| `make worldctl` | 世界套件管理工具。 | `worldctl` |

**Windows 支援**：請加上 `.exe` 尾碼（例如 `make mud.exe`），不需要 MinGW。

**發行包**：`make dist` 產生 Linux (`.tar.gz`) 與 Windows (`.zip`) 壓縮檔，內含執行檔、`web/` 與世界內容。解壓後在該目錄執行 `./bin/mud`。GitHub Actions 在推送 `v*` 標籤時以相同指令建立 Release。

### 🎮 啟動伺服器

統一的進入點讓您能透過參數自由切換 Mudlib。

```bash
# 選項 1：一個伺服器提供所有世界（建議）
./bin/mud -worlds mudlib/worlds -common mudlib/common -data data

# 選項 2：單一世界
./bin/mudhub -mudlib mudlib/worlds/formosa-saga -common mudlib/common -data data/formosa-saga

# 選項 3：舊版 FS MUD (需要加上 -legacy 旗標以開啟相容模式)
./bin/mudhub -platform-auth=false -mudlib mudlib/worlds/fantasy-space -master /adm/obj/master.c -legacy
```

**常用指令參數：**
- `-mudlib <路徑>`：Mudlib 目錄（`mudhub` 必填）。
- `-master <檔案>`：Master 物件在 Mudlib 中的路徑（預設: `master.c`）。
- `-legacy`：開啟舊版 LPC 相容模式（剥除修飾詞、標準心跳等）。
- `-port <編號>`：網頁介面 / WebSocket 埠號（預設: `8080`）。
- `-telnet <編號>`：Telnet 伺服器埠號，供自動化測試或舊版客戶端使用（預設: `4000`）。

### 🚀 快速開始

1. **啟動伺服器**：`make mud && ./bin/mud -worlds mudlib/worlds -common mudlib/common -data data`
2. **登入遊戲**：開啟瀏覽器訪問 `http://localhost:8080`。
3. **建立角色**：輸入帳號後，選擇**物種 (Race)** 與 **天性 (Nature)**。

### 🌌 跨服通訊 (Federation)

不同伺服器可透過 Hub 交換簽章訊息，**預設關閉**。啟用方式、安全模型與限制見 [Federation 說明](docs/federation.md)。

- **跨服聊天**：`fs <訊息>`。未啟用 Federation 時只送達本機各世界。
- 舊版的跨界移動 (`fsgoto`) 等功能因舊通道沒有認證已移除，目前不運作。

### 🎮 玩家互動與介面

在 MudHub 中，您不需要辛苦輸入中文名稱。
- **查看**：輸入 `look` 會看到 NPC 及其 ID，例如 `[公會會長 艾德蒙(edmund)]`。
- **點擊**：在網頁上直接點擊 NPC 名稱即可自動執行 `look`。
- **詢問**：使用 `ask <ID> <話題>`。例如：
    - `ask edmund help` (尋求幫助)
    - `ask edmund job` (詢問工作)
    - `ask edmund topics` (列出所有可聊的話題)

### 💻 Web IDE (線上編輯器)

MudHub 內建了 Web IDE，供管理員 (god) 與巫師 (wizard) 直接透過瀏覽器編輯與儲存 LPC 腳本。
- **權限**：需使用具有 `god` 或 `wizard` 身份的帳號登入。
- **使用方式**：支援即時存檔並立即反映在運作中的伺服器，讓開發流程更加順暢。

### 📂 目錄結構與文件

- `/mudos`: Go 模組：伺服器進入點 (`cmd`)、引擎 (`driver`) 與 LPC 執行器 (`evaluator`)。
- `/mudlib`: 遊戲內容 (房間、NPC、指令、標頭檔)。
- `/web`: 前端網頁資源。
- [**Efuns 參考手冊**](docs/README-efuns.md)：完整的內建函式清單與用法說明。
- [**LM 系統手冊**](docs/README-lm.md)：輕量創界沙盒世界的操作指南。
- [**更新歷史 (History)**](History.md)：版本歷史與更新日誌。

---

## 🔗 連結
[https://mud.1li.tw](https://mud.1li.tw)

## 📜 授權

本專案基於 MIT 授權協議開放原始碼。
