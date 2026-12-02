# MudHub World 規格

描述**目前已實作**的行為。修改行為時請同步更新本文件與對應測試。

## 1. Manifest（`manifest.json`，格式版本 1）

解析與驗證：`mudos/internal/manifest`（`cmd/mud` 與 `cmd/fsmud` 共用）。`mudlib/tools/world_utils.py` 重複同一套規則，由 `TestPythonToolRulesMatch` 比對 pattern 與版本常數。

| 欄位 | v1 | 規則 |
|---|---|---|
| `manifest_version` | 必填 | `1`。缺少視為舊版格式：照常載入並記警告。大於支援值則拒絕 |
| `world_id` | 必填 | `^[a-z0-9][a-z0-9_-]{0,63}$`。建立後不可變更（見第 3 節） |
| `mudlib_id` | 選填 | 預設同 `world_id`。`^[a-z0-9][a-z0-9._-]{0,63}$` |
| `version` | 必填 | `MAJOR.MINOR.PATCH`。目前只顯示於 `/api/worlds`，不做版本比較 |
| `requires.driver_api` | 選填 | 世界所需的最低 Driver API。大於 `driver.APIVersion` 則拒絕載入（舊版格式同樣檢查） |
| `publish` | 選填 | 同意併入的伺服器主機名稱，例如 `mud.1li.tw`。上傳世界必須有；內建世界不需要（見 `world-publishing.md`） |
| `source.world_id` / `repository` / `commit` | 選填 | 衍生世界的來源，由 `worldctl` 寫入（見 `repository.md`）。Gateway 僅解析保存；不由 `/api/worlds` 公開 |
| `name`、`name_en`、`description`、`rating` | 選填 | `/api/worlds` 輸出 |
| `features` | 選填 | 物件，值可為任意 JSON。Gateway 只解讀 `platform_auth: true`（支援平台帳號，見 `platform-accounts.md`）；網頁用部分鍵控制面板（見下方） |
| `i18n_overrides` | 選填 | `語系 → 鍵 → 字串` |
| `start_room` | 選填 | 由 `common/std/login.c` 使用（`validate_world.py` 要求必填） |
| `engine` | 選填 | 舊版 mudlib（`fantasy-space`）用的直譯器選項，**只有內建世界採用，上傳世界忽略**；全省略時與先前行為相同。欄位：`master`、`simul_efun`（世界內的絕對路徑，不可含 `..`）、`global_include`、`strip_modifiers`（移除 static、varargs、nomask）、`heartbeat_ms`（0 或 100–60000）、`cleanup_minutes`（0–1440）、`no_common`（不疊上 `mudlib/common`）、`writable_paths`、`mudos_compat`（見下）。每個世界各自生效，不影響其他世界 |

**`engine.writable_paths`**：正式環境的世界目錄是唯讀的，只有 `/data`、`/log` 導向資料目錄。舊版 mudlib 把少數記錄檔寫在世界目錄裡（例如 fantasy-space 的 `/adm/etc/banned_ip`、`/open/death/death_record`），把這些路徑前綴列在這裡，寫入就改存到資料目錄的 `_world/` 之下；讀取時先看到那裡的內容，沒有才讀世界目錄原有的檔案。每一項必須是乾淨的絕對路徑，不能是 `/`、`/data`、`/log` 或它們之下的路徑，最多 32 項。程式碼目錄不要列進來。這個選項只有內建世界採用。

**`engine.mudos_compat`**：給依舊版 MudOS 寫成的 mudlib（fantasy-space）用，開啟後：`sscanf` 的回傳值把 `%*` 略過的轉換也算進去（舊程式拿 `sscanf(file, "/data/%*s")` 當路徑判斷）；`explode` 略過字串開頭的分隔符號（`explode("/adm/x", "/")` 得到 `({"adm", "x"})`）；`file_name()`／`base_name()` 不帶 `.c`；啟用 uid/euid 權限模型（物件建立時由 master 的 `creator_file()` 決定 uid，`seteuid()` 要經過 master 的 `valid_seteuid()`，`export_uid()` 把自己的 euid 交給別的物件）。沒有開啟時，`getuid`／`geteuid` 是簡化版（`/adm/` 下是 root，其餘一律 `"User"`），`seteuid` 與 `export_uid` 不做事。

**記錄檔大小**：`/log` 下的記錄檔（`write_file` 附加寫入）達到 2 MiB 就改名為 `<檔名>.1`（覆蓋舊的備份）再重新開始，每個記錄檔最多佔用 4 MiB。

其他欄位（如 `exclude_cmds`、`custom_fields`）屬於 MudLib 或工具，Gateway 忽略但不拒絕。

舊版格式沿用較寬鬆的 `world_id` 規則（`^[A-Za-z0-9][A-Za-z0-9._-]*$`），缺少時使用目錄名稱。

多世界模式下，不合格的世界會被略過；單一世界模式（`cmd/fsmud`）下伺服器不啟動。沒有 `manifest.json` 的 mudlib 在單一世界模式照舊可用。

**新增世界**：執行 `python3 mudlib/tools/new_world.py`，缺少的值會逐一提問，建立前顯示摘要供確認與修改。建立時不需要任何帳號。也可用參數提供：`<world_id> --name <名稱> [--builtin | --publish] [--host <主機>] [--dir <位置>]`；`-y` 或非終端機執行時不提問，此時沒有 `--publish` 也沒有指定本儲存庫外的位置，就建立內建世界。

- **自己的世界**（終端機提問的預設）：建立在本儲存庫之外，放到自己的 GitHub 儲存庫。選擇同意併入時，`manifest.json` 加入 `"publish": "<主機>"`；也可以之後再加（見 `world-publishing.md`）。
- **內建世界**：建立在 `mudlib/worlds/<world_id>/`，之後執行 `make test-worlds`。不需修改 Gateway 程式、建置設定或 CI。

`mudlib/worlds/` 下不以 `_`、`.` 開頭的目錄**整個打包**進正式映像與發行檔，只放世界運作需要的檔案（給玩家在遊戲內閱讀的文字也算）。小說原稿等素材放在本儲存庫以外。未完成的世界不要放在這裡提交或部署。

`make test-worlds`（`scripts/test-worlds.sh`，CI 也會執行）對每個世界跑 `validate_world.py`、`audit_schema_usage.py` 與使用空資料目錄的 LPC 測試。世界若有專屬檢查，放在 `tests/check.sh`，會一併執行。

### 網頁面板

| `features` 鍵 | 面板 | 資料來源 |
|---|---|---|
| `mvvm_ui` | 側欄「當前場景」 | 房間 `look_room()` 呼叫 `ui_bridge_d->push_room_view()` |
| `quest_engine` | 側欄「任務追蹤」 | 共用任務引擎 `push_quest_list()` |
| `map` | 小地圖 | 房間送出 `{"ui": "minimap"}` |

**只有明確設為 `false` 才隱藏。** 沒有宣告的鍵照常顯示，舊版 manifest 與單一世界模式不受影響。`true` 不會讓面板自己有資料，世界仍須送出對應內容。角色狀態面板一律顯示。

NPC 的場景按鈕：支援共用 `talk` 指令的角色（有 `query_dialogue()`）送出 `talk <id>`，其他送出 `look <id>`。

### 角色狀態清單（`info` 指令與角色面板）

`info`／`score` 指令與網頁角色面板由 `common` 提供，只顯示角色給的清單，不認識任何屬性的規則。世界要自訂內容，在角色（`std/user.c`）實作 `mixed *query_status_entries(int detail)`；不要覆寫 `cmd_info.c`。沒有實作時使用預設清單（`ui_bridge_d` 的 `default_status_entries`），只列角色實際擁有的資料。

| 欄位 | 內容 |
|---|---|
| `key` | 識別字 |
| `label` | 顯示名稱，由世界決定（含語言） |
| `value` | 整數或字串；字串可含顏色標籤 |
| `max` | 選填，大於 0 時畫量表 |
| `note` | 選填，附註；只出現在文字版 |
| `group` | 選填，段落標題；同一段落的項目要相鄰。段落中的整數在面板排成兩欄 |

依清單順序顯示，沒有的項目不列。`detail` 為 1 表示玩家主動查看；面板在背景頻繁以 0 呼叫，**查詢時會改變遊戲狀態的段落只能在 `detail` 為 1 時加入**。要刷新面板時呼叫 `ui_bridge_d->push_char_view(who)`。

### 世界主題

世界目錄下的 `web/theme/` 為選用：`theme.css` 與 `manifest.json`（`css_vars`；`title` 會取代分頁與頁首標題，一般不需要設定）。可用變數：`--bg-primary`、`--bg-secondary`、`--bg-card`、`--accent`、`--accent-dim`、`--text-main`、`--text-muted`、`--border-color`，以及白天背景 `--sky-day`。

側欄面板（角色、任務、場景、小地圖）把世界送出的值一律顯示為文字，HTML 不會生效；`money` 支援顏色標籤。小地圖的格子名稱只接受英數字、`_`、`-`。

網頁只能取得主題目錄中這些副檔名的檔案：`.css`、`.json`、`.png`、`.jpg`、`.jpeg`、`.gif`、`.webp`、`.woff`、`.woff2`。其他類型（包括 HTML、SVG、JavaScript）回 404。主題檔案與平台同源，回應帶有 `nosniff` 與 `sandbox` 標頭。單一世界伺服器（`cmd/fsmud`）沒有這項限制。

### 隨世界發佈的靜態資料

遊戲讀取的靜態檔放在世界目錄的 `data/`（例如事件定義、聚落 YAML）。資料目錄（`-data`）找不到時會讀到這裡，映像與發行檔也會一併打包。存檔（`.o`）、`data/user/` 不可放在這裡。

## 2. 兩種身分

| | MudLib 身分 | 伺服器身分 |
|---|---|---|
| 意義 | 這是哪一套 MudLib | 這一台部署在跨服網路上的名稱 |
| LPC | `system_d->query_mudlib_id()`、`query_mudlib_name()` | `query_server_id()`、`query_server_name()`、`set_server_identity(name, id)` |
| 來源 | manifest，不可在遊戲內修改 | `/data/system.o`；未改名時沿用 MudLib 身分 |

- Federation 的顯示名稱預設使用**伺服器身分**；舊跨服腳本的 `FS_MUDLIB_ID` / `FS_MUDLIB_NAME` 巨集也指向它（名稱沿用歷史命名）。
- 舊版 `system.o`（只有 `mudlib_id` / `mudlib_name`）首次載入時遷移為伺服器身分。
- 伺服器身分是自行宣告的名稱，**不是經過認證的節點身分**；後者是 Federation 的 `node_id`（見 `docs/federation.md`）。

## 3. `world_id` 不可變

世界成功啟動後，資料目錄寫入 `.world.json`（`world_id`、`mudlib_id`、世界目錄名稱、建立時間）。

- 資料目錄紀錄的 `world_id` 與 manifest 不符 → 拒絕。
- 多世界模式：同一世界目錄曾以其他 `world_id` 在同一 data 根目錄建立過資料 → 拒絕。
- 單一世界模式只做第一項。未指定 `-data` 時路徑由 `world_id` 推導，改 ID 會得到新目錄而**偵測不到**。
- 同時改目錄名稱與 `world_id` 偵測不到。
- 沒有紀錄的既有資料目錄在首次成功啟動時補上。`mudlib_id` 只在建立紀錄時寫入，之後不更新、不比對。
- 這是防止設定錯誤的檢查，**不是安全保證**：具權限的 LPC 可以改寫該檔。

手動改名（要保留角色時）：

1. 停機並備份整個 data 根目錄。
2. 世界目錄與 manifest 的 `world_id` 一起改為新 ID（`validate_world.py` 要求兩者相同）。
3. 將資料目錄改名為新 ID，修改其中 `.world.json` 的 `world_id`。
4. 使用平台帳號時，修改 `platform/accounts.json`：每個帳號 `characters` 內的舊 `world_id` 鍵改為新 ID。漏掉這步，角色存檔仍在，但帳號找不到角色。
5. 改引用舊名稱的測試與文件。

第 4 步沒有工具支援，也沒有實測過整套流程。不需保留角色時只做第 2、5 步。

## 4. Overlay 優先順序

| 操作 | 順序 |
|---|---|
| 讀取、`file_size`、`get_dir`、`load_object`、`inherit` | World → Common → EmbeddedFS（`get_dir` 只合併磁碟層） |
| 同上，路徑位於 `/data` 或 `/log` | DataPath / LogPath → World → Common |
| `#include` | World → Common → EmbeddedFS（**不查** DataPath / LogPath） |
| 寫入 | `/data` → DataPath；`/log` → LogPath；其他 → World。永不寫入 Common |

- 覆寫以**整個檔案**為單位，不合併內容。
- 位於 Common 的檔案進行 `#include` / `inherit` 時，仍先查 World 層。
- `#include <x.h>` 先找 `/include/x.h`，再找相對路徑；`#include "x.h"` 順序相反。路徑順序優先於層順序：第一個候選路徑查完所有層，才換下一個。
- Common 的唯讀是 Driver 寫入路徑的保證，沒有 OS 層保護。

### 什麼放在 Common

目標是遊戲系統集中在 `mudlib/common/`，世界盡量只放內容（場景、NPC、物品、任務、地圖）與設定。

- **`common/cmds/` 的每個指令會出現在所有世界**（`get_dir` 合併兩層），包括由 `_template` 建立與玩家上傳的世界。不需要的世界在 manifest 的 `exclude_cmds` 列出。
- 指令需要某個系統或角色能力時，實作 `int query_available()`；回傳 0 時 `command_d` 不登記它，`help` 也不列出（例如沒有 `/secure/skill_d.c` 的世界沒有 `learn`）。同一個指令詞仍可由其他可用的指令提供。多個指令登記同一個指令詞時，`command_d` 依檔名順序掃描 `/cmds/` 再掃描 `/cmds/admin/`，**後掃到的生效**。
- 全域變數不可與函式同名（包括繼承來的函式）：變數會蓋掉函式。例如角色檔宣告 `string id;` 會讓 `present()` 找不到玩家，帳號請用 `user_id`。`restore_object` 不會以存檔內容覆蓋函式。
- 目前不開放攻擊玩家。世界裡會傷害目標的指令或招式，要在扣資源前呼叫 `load_object("/secure/pk_d.c")->refuse_player_attack(me, target)`，回傳 1 就停止；治療類不受限。
- 角色檔（`std/user.c`）覆寫 `common` 版本時，要 `inherit "/std/retire.c"`，並在存檔函式裡於 `query_retired()` 為真時直接返回；否則 `suicide` 不能使用，或退場的舊角色會被寫回存檔。
- `net_dead()` 要在存檔後把角色物件銷毀。每次登入都會建立新物件並讀存檔，留下舊的會變成同一 ID 的分身，給它的物品不會被保存。角色有跟隨與寵物功能時 `inherit "/std/offline.c"`，存檔後呼叫 `remove_offline_body()`（一併解除跟隨、移除寵物與身上的物品物件）。排在角色身上的 `call_out` 會跟著消失，需要延續的狀態（例如死亡後等待復活）要在 `setup()` 補上。
- 覆寫 `std/login.c` 時，建立新角色必須先通過 email 認證：`inherit "/std/email_login"`，提供 `query_browser_lang()` 與 `email_verified(string email)`，在 `email_begin(帳號或角色 id)` 之後才開始建角；角色存檔後呼叫 `email_bind(email, id)`，刪除角色時呼叫 `email_release(id)`。細節見 [platform-accounts.md](platform-accounts.md#建立角色的-email-認證)。
- 覆寫 `std/login.c` 時，輸入處理函式不可與角色方法同名（尤其是 `get_id`）：別的程式對 `users()` 裡的物件呼叫角色方法時，停在登入畫面的連線會執行到它，並接走呼叫者的下一句輸入。`find_player` 會略過 `/std/login.c` 物件，但 `users()` 仍包含它們。
- `common` 的指令需要世界目錄配置時，由世界在 `include/config.h` 定義，`common` 用 `#ifndef` 提供預設值。例如巫師不需另外授權就能 `clone` 的目錄是 `WIZARD_CLONE_PATHS`（預設對應 `_template` 的配置）。
- 指令詞可以有各語言的版本：指令實作 `mapping query_localized_verbs()`，回傳 `([ 原指令詞: ([ 語言: 詞 ]) ])`。任何語言的詞都能輸入，`main()` 收到的是原指令詞；指令清單與 `help` 只列玩家語言的詞。
- 物品指令分成多個檔案，世界可個別用 `exclude_cmds` 排除：`cmd_inventory.c`（`inventory`、`i`、`wear`、`wield`、`remove`）、`cmd_get.c`、`cmd_take.c`（`get` 的同義詞）、`cmd_drop.c`、`cmd_give.c`、`cmd_appraise.c`（`appraise`、`identify`）。說明只列出該世界登記了的 `give`、`appraise`。
- 物品指令向角色取得下列內容，角色沒有實作就不顯示或不支援：
  - `string query_inventory_summary()`：`inventory` 清單下方的文字（負重、財富等），不需要時回傳空字串。
  - `string query_overweight_message()`：超重時的說明；沒有時顯示一般的背包已滿訊息。
  - `string query_value_text(int amount)`：`appraise` 的價值寫法。
  - `int equip(object item)`、`unequip_slot()`、`query_equip()`：`wear`、`wield`、`remove` 需要。沒有 `equip()` 時回覆沒有裝備系統。
  - `void refresh_equipment()`：`drop`、`give` 之後呼叫，卸下已不在身上的裝備。
- `time` 指令由 `common` 提供，世界不覆寫。時間系統 `/secure/nature_d.c` 實作 `string query_time_report(object me)` 時整份顯示；沒有時只顯示它的 `query_weather_string()` 與 `query_game_time()`。沒有 `/secure/nature_d.c` 的世界沒有 `time`。
- `map` 指令由 `common` 提供，世界不覆寫。地圖守護進程 `/secure/map_d.c` 必須有 `string draw_map(object me, int range)`；可選 `string draw_region_map(object me, string name)`（`map <名稱>` 先問它，不認得回傳 0 才當作範圍數字）與 `string query_region_help()`（附在 `help map` 後）。沒有 `/secure/map_d.c` 的世界沒有 `map`。
- `practice` 指令由 `common` 提供，世界不覆寫。技能守護進程 `/secure/skill_d.c` 要有 `query_all_skills()`、`query_skill_name(sid)` 與 `int practice_skill(object me, string sid)`（檢查並扣除修練消耗、加熟練度；資源不足時自己說明並回傳 0）；可選 `resolve_skill_id(input)`。沒有 `practice_skill()` 的世界沒有 `practice`。
- `gather`（`collect`）指令由 `common` 提供，世界不覆寫，也沒有系統需求。採集由世界資料決定：房間的 `do_gather(me, arg)`、房間 `can_gather_herb` 加上 `/daemon/world_state_d.c` 的 `gather_herb(me)`、目標物件的 `do_gather(me, arg)`、屍體的 `query_harvest_data()` / `set_harvest_data()`（`([ "chance": 機率, "file": 物品檔 ])`）。
- `quest`（`quests`、`task`、`tasks`）指令由 `common` 提供，世界不覆寫。任務引擎 `/daemon/quest_engine_d.c`（`common` 有預設版，世界可覆蓋）實作 `string query_all_status_report(object who)` 時先整份顯示，並可用 `int manages_quest(string qid)` 告訴清單哪些任務已涵蓋、不要重複列出（預設為 `query_quest(qid)` 有定義）；其餘任務依 `/secure/quest_d.c` 的 `query_quest_info(qid)`（舊式，含目標進度）或引擎的任務定義列出。引擎有 `accept_quest()` 才開放 `accept`、`choose`、`info` 子指令。
- JSON 裝備範例見 `_template/items/`：`item_type` 為 `weapon` 或 `armour`，部位與數值寫在 `props`（`slot`、`attack`、`defence`、`slot_name`）。
- `common/std/user.c`（`_template` 與新世界使用）存檔時保存背包第一層物品：檔案型物品記檔名，JSON 道具（`/std/json_item.c`）連同 JSON 資料；容器裡的東西與裝備狀態不保存，讀檔後物品都在背包裡、沒有穿戴。`net_dead()` 存檔後會銷毀角色與身上的物品物件。它的 `create()` 呼叫 `enable_commands()`（`living()` 為真），`set_id()` 在名稱還是預設的「無名氏」時以帳號名稱當名稱。自己有 `std/user.c` 的世界要自行處理這幾件事。
- 玩家說話時，同房間的 NPC 由 `catch_tell` 收到 `名字 說：「內容」`（`std/npc.c` 依這個格式解析關鍵字與任務口令）。NPC 的延遲回話（`call_out`）沒有目前玩家，因此 NPC 之間不會互相觸發。
- 檔案可以搬進 Common 的條件：它繼承、引用、載入的每個檔案也都在 Common，而且沒有寫死世界內容的路徑。
- 世界差異放在世界自己的 `include/*.h`、`data/` 與 manifest：Common 的程式 `#include` 時會先查 World 層。
- 世界裡留著同名副本就會蓋過 Common，搬移時要刪掉各世界的副本。

測試：`TestOverlayPrecedenceAcrossAllReadPaths`、`TestIncludeDoesNotConsultDataPath`、`driver/overlay_test.go`。

## 5. 生命週期

- **啟動**：`gateway.LoadWorlds` 逐一載入；單一世界失敗只略過該世界。
- **卸載**：`Hub.UnloadWorld(ctx, id)`（僅程式內呼叫，沒有遠端或遊戲內介面）。自 Registry 移除 → 線上玩家 `DetachSession`（觸發 `net_dead`）並回大廳 → 結束該世界 worker → `Driver.Stop`。停止後的 instance 不重用；目前沒有執行期重新載入，需重啟程序。
- **關機**：收到 SIGINT / SIGTERM 後停止接受連線，對所有世界執行上述流程，上限 20 秒；第二次訊號立即結束。
- **玩家進度是否保存取決於 MudLib 的 `net_dead`**。啟用平台認證時，同一帳號的下一條連線會等到 `net_dead` 返回才進入世界。
- 卡住的世界（例如巢狀迴圈）逾時後放棄：其排程停止，但尚未處理的玩家可能沒有存檔。
- 例外：單一世界模式的 LPC `shutdown()` 仍直接結束程序，**不經過**上述存檔流程。多世界模式會拒絕 `shutdown()`。
- 啟用 Federation 時，卸載世界不會更新已公告的世界清單。

## 6. 隔離限制

腳本與靜態網頁路由經由連結存取世界目錄以外的檔案會被拒絕（`internal/confine`）。指向目錄內的相對連結可用，絕對路徑的連結不可用。

所有世界位於同一 OS 程序：沒有記憶體或 CPU 配額，也不是 sandbox。
