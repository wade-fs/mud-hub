// std/user.c - 通用玩家物件基底類別 (World-Agnostic)
// 移除特定小說硬編碼，保留通用存檔路徑 /data/...

#include "/include/config.h"
#include "/include/ansi.h"

inherit "/std/living.c";
inherit "/std/combat.c";
inherit "/std/retire.c";

// ── 屬性宣告 ────────────────────────────────────────────
string user_id;  // 不可命名為 id：變數會蓋掉 id() 函式，present() 就找不到玩家
string password;
string role;         // "player", "wizard", "god"
string lang;         // 語系設定
string guild;        // 職業/公會
string guild_rank;
int    guild_exp;
int    bank_balance;
int    last_bank_time;
string *write_paths;
mapping aliases;
mapping quests;         // 任務紀錄
mapping quest_flags;    // 任務分支選擇紀錄
mapping muted_channels;
mapping explored_rooms;
string last_location;
mixed  *saved_inventory;  // 存檔時才填入：背包物品（([ "file": 檔名, "json": JSON 資料或 0 ])），讀檔後立即還原並清空
string cwd;
string in_edit;

// ── 存檔路徑 ─────────────────────────────────────────────
string query_save_file() {
    return "/data/user/" + user_id;
}

// ── 別名初始化 ─────────────────────────────────────────────
void init_aliases() {
    if (!aliases || sizeof(aliases) == 0) {
        aliases = ([
            "n" : "go north",    "s" : "go south",
            "e" : "go east",     "w" : "go west",
            "ne": "go northeast","nw": "go northwest",
            "se": "go southeast","sw": "go southwest",
            "u" : "go up",       "d" : "go down",
            "l" : "look",        "i" : "inventory",
            "sc": "score"
        ]);
    }
}

void create() {
    ::create();
    if (!quests)         quests = ([]);
    if (!quest_flags)    quest_flags = ([]);
    if (!muted_channels) muted_channels = ([]);
    if (!explored_rooms) explored_rooms = ([]);
    init_aliases();
    role = "player";
    lang = "zh-TW";
    write_paths = ({});
    enable_commands(); // living(this_object()) 才會為真，別的程式靠它分辨生物
}

// ── 設定與查詢 ──────────────────────────────────────────
void set_id(string v) {
    ::set_id(v);
    user_id = v;
    // 世界沒有自訂建立角色的流程時，名稱不能停在預設的「無名氏」
    if (!stringp(name) || name == "" || name == "無名氏") set_name(v, ({ v }));
}
string query_id()         { return user_id; }
string get_id()           { return user_id; }
void set_password(string v){ password = v; }
string query_password()   { return password; }
void set_role(string v)   { role = v; }
string query_role()       { return role; }
void set_lang(string v)   { lang = v; }
string query_lang()       { return lang; }
void set_guild(string v)  { guild = v; }
string query_guild()      { return guild; }
int  query_bank()         { return bank_balance; }
void set_bank(int v)      { bank_balance = v; }
void set_in_edit(string path) { in_edit = path; }
// 關閉編輯器、離線時呼叫：釋放 Web IDE 的檔案鎖
void cleanup_editor() {
    object ide_d = find_object("/secure/ide_d.c");
    if (ide_d) ide_d->release_all_locks(this_object());
}
string query_cwd()        { return cwd ? cwd : "/"; }
void set_cwd(string v)    { cwd = v; }
string query_last_location()        { return last_location; }
void set_last_location(string loc)  { last_location = loc; }
string *query_write_paths()         { return write_paths ? write_paths : ({}); }
void set_write_paths(string *p)     { write_paths = p; }
mapping query_quests()    { return quests; }
mapping query_aliases()   { return aliases; }
void set_alias(string k, string v) { if (!aliases) aliases = ([]); aliases[k] = v; }
void remove_alias(string k)        { if (aliases) map_delete(aliases, k); }

// ── 任務與分支旗標 ────────────────────────────────────────
mixed query_quest(string qid) {
    if (!quests) quests = ([]);
    return quests[qid];
}
void set_quest(string qid, mixed data) {
    if (!quests) quests = ([]);
    quests[qid] = data;
}
mixed query_quest_flag(string key) {
    if (!quest_flags) return 0;
    return quest_flags[key];
}
void set_quest_flag(string key, mixed val) {
    if (!quest_flags) quest_flags = ([]);
    quest_flags[key] = val;
}
mapping query_all_quest_flags() {
    if (!quest_flags) quest_flags = ([]);
    return quest_flags;
}

// ── 探索 ─────────────────────────────────────────────────
void mark_explored(string room_path) {
    if (!explored_rooms) explored_rooms = ([]);
    explored_rooms[room_path] = 1;
}
int query_explored(string room_path) {
    if (!explored_rooms) return 0;
    return explored_rooms[room_path] ? 1 : 0;
}

// ── 存檔 / 讀檔 ─────────────────────────────────────────
// 背包只存第一層物品：檔案型物品記檔名；JSON 道具（/std/json_item.c）另存它的 JSON 資料。
// 容器裡的東西與裝備狀態不存，讀檔後物品都在背包裡、沒有穿戴。
mixed *collect_inventory() {
    mixed *list = ({ });
    foreach (object ob in all_inventory(this_object())) {
        string file = object_name(ob);
        int pos = strsrch(file, "#");
        if (pos != -1) file = substr(file, 0, pos);
        mapping json = function_exists("query_json_data", ob) ? ob->query_json_data() : 0;
        if (file == "/std/json_item.c" && !mapp(json)) continue;
        list += ({ ([ "file": file, "json": json ]) });
    }
    return list;
}

void restore_inventory() {
    if (!arrayp(saved_inventory)) return;
    foreach (mixed entry in saved_inventory) {
        if (!mapp(entry) || !stringp(entry["file"])) continue;
        object ob = clone_object(entry["file"]);
        if (!ob) continue;
        if (mapp(entry["json"]) && function_exists("init_from_json", ob)) ob->init_from_json(entry["json"]);
        move_object(ob, this_object());
    }
    saved_inventory = 0;
}

void do_save() {
    if (!user_id || user_id == "" || query_retired()) return;
    saved_inventory = collect_inventory();
    save_object(query_save_file());
    saved_inventory = 0; // 清單只在寫檔時使用，留著會在之後的存檔前變成過期資料
}
void save() { do_save(); }

int do_restore() {
    if (!user_id || user_id == "") return 0;
    string sf = query_save_file();
    if (file_size(sf + ".o") > 0) {
        string who = user_id;
        restore_object(sf);
        set_id(who); // 舊存檔的識別字清單是空的，名稱也可能還是預設值
        recalc_stats(); // 裝備物件不存檔，衍生數值要依目前裝備重算
        restore_inventory();
        return 1;
    }
    return 0;
}

// ── 別名與輸入處理 ────────────────────────────────────────
string expand_alias(string input) {
    if (!aliases || !input || input == "") return input;
    string verb, rest;
    int sp_idx = strsrch(input, " ");
    if (sp_idx < 0) {
        verb = input;
        rest = "";
    } else {
        verb = substr(input, 0, sp_idx);
        rest = substr(input, sp_idx + 1, strlen(input) - sp_idx - 1);
    }
    if (aliases[verb]) {
        return rest != "" ? (aliases[verb] + " " + rest) : aliases[verb];
    }
    return input;
}

mixed process_input(string input) {
    input = trim(input);
    if (!input || input == "") return 0;

    string orig = input;
    input = expand_alias(input);

    if (substr(input, 0, 1) == "'") {
        string arg = substr(input, 1, strlen(input) - 1);
        return ::process_input("say " + arg);
    }

    int res = ::process_input(input);
    if (!res && input != orig) {
        return input;
    }
    return res;
}

// 房間清單與訊息裡的玩家以名字顯示，沒有自訂簡述時不顯示預設的「某個東西」
string query_short() {
    string base = ::query_short();
    if (!base || base == "" || base == "某個東西") return query_name();
    return base;
}

// 別人 look 這個玩家：沒有自訂描述時，列出名字與身上的裝備
string query_long() {
    string base = ::query_long();
    string who = query_name();
    string text;
    string *worn = ({});

    if (base == "這是一個沒有描述的東西。" || !base || base == "") {
        text = select_lang(([
            "en":    who + " is here.\n",
            "zh-TW": who + "站在這裡。\n",
            "zh-CN": who + "站在这里。\n"
        ]));
    } else {
        text = base;
        if (text[<1..<1] != "\n") text += "\n";
    }
    foreach (string slot in ({ SLOT_WEAPON, SLOT_HEAD, SLOT_BODY, SLOT_HANDS, SLOT_FEET, SLOT_SHIELD })) {
        object item = query_equip(slot);
        if (item) worn += ({ item->query_name() });
    }
    if (sizeof(worn)) {
        text += select_lang(([
            "en":    "Equipped: " + implode(worn, ", ") + "\n",
            "zh-TW": "身上裝備：" + implode(worn, "、") + "\n",
            "zh-CN": "身上装备：" + implode(worn, "、") + "\n"
        ]));
    }
    return text;
}

// ── look 委派 ───────────────────────────────────────────
void do_look() {
    object room = environment(this_object());
    if (!room) { write("你不在任何地方。\n"); return; }
    write("{HIW}" + to_string(room->query_short()) + "{NOR}\n");
    write(to_string(room->query_long()));
    mapping ex = room->query_exits();
    if (ex && sizeof(ex) > 0) {
        write("{CYN}出口：{NOR} " + implode(keys(ex), "  ") + "\n");
    } else {
        write("{YEL}（此處無明顯出口）{NOR}\n");
    }
    object *inv = all_inventory(room);
    foreach (object ob in inv) {
        if (ob == this_object()) continue;
        write("  " + to_string(ob->query_short()) + " 在這裡。\n");
    }
}

void write_prompt() {
    write("> ");
}

void net_dead() {
    cleanup_editor();
    do_save();
    // 身上的物品不隨角色銷毀自動清掉；重新登入時依存檔另外建立
    foreach (object item in all_inventory(this_object())) destruct(item);
    destruct(this_object());
}
