// mudlib/std/user.c

#include "/include/config.h"
#include "/include/ansi.h"
#include "/include/race.h"
#include "/include/background.h"
#include "/include/globals.h"

inherit "/std/living.c";
inherit "/std/combat.c";
inherit "/std/retire.c";
inherit "/std/offline.c";

// ── 屬性宣告 ────────────────────────────────────────────
string user_id, password, role; // 不可命名為 id：會蓋掉 id() 函式
string full_id;  // 星際網路全域識別字：username@mudlib_id，例如 wade@formosa.saga
string nature;
string background; // 《遺忘的世界》身世背景
string guild; // 🚀 新增：職業/公會
string guild_rank; // 🚀 新增：公會職位
string lang; // 🚀 新增：語系設定
string in_edit; // 🚀 新增：Web IDE 正在編輯的檔案路徑
string cwd;     // 🚀 新增：當前工作目錄 (CWD)
int    guild_exp;  // 🚀 新增：公會貢獻/經驗
int    bank_balance; // 🚀 新增：銀行存款
int    last_bank_time; // 🚀 新增：上次計算利息時間
string *write_paths;
mapping aliases;
mapping quests; // 🚀 新增：任務紀錄
mapping muted_channels; // 🚀 新願：屏蔽的頻道
mapping explored_rooms; // 🚀 新增：已探索房間 ([ "room_file": 1 ])
string *saved_inventory = ({ });
string last_location;

// ── 查詢 ──────────────────────────────────────────────────

// ── 初始化 ───────────────────────────────────────────────
void init_aliases() {
    if (!aliases || sizeof(aliases) == 0) {
        aliases = ([
            "n" : "go north",
            "s" : "go south",
            "e" : "go east",
            "w" : "go west",
            "ne": "go northeast",
            "nw": "go northwest",
            "se": "go southeast",
            "sw": "go southwest",
            "u" : "go up",
            "d" : "go down",
            "north" : "go north",
            "south" : "go south",
            "east" : "go east",
            "west" : "go west",
            "northeast": "go northeast",
            "northwest": "go northwest",
            "southeast": "go southeast",
            "southwest": "go southwest",
            "l" : "look",
            "i" : "inventory",
            "sc": "score"
        ]);
    } else {
        if (!aliases["ne"]) aliases["ne"] = "go northeast";
        if (!aliases["nw"]) aliases["nw"] = "go northwest";
        if (!aliases["se"]) aliases["se"] = "go southeast";
        if (!aliases["sw"]) aliases["sw"] = "go southwest";
        if (!aliases["northeast"]) aliases["northeast"] = "go northeast";
        if (!aliases["northwest"]) aliases["northwest"] = "go northwest";
        if (!aliases["southeast"]) aliases["southeast"] = "go southeast";
        if (!aliases["southwest"]) aliases["southwest"] = "go southwest";
    }
}

void create() {
    ::create();
    if (!quests) quests = ([]);
    if (!muted_channels) muted_channels = ([]);
    if (!explored_rooms) explored_rooms = ([]);
    init_aliases();
    
    write_paths = ({ }); 
    cwd = "/"; // 🚀 預設為根目錄
}

// ── 查詢函式 ────────────────────────────────────────────
string query_in_edit() { return in_edit; }
void set_in_edit(string path) { in_edit = path; }
string query_cwd() { 
    if (!stringp(cwd) || cwd == "") return "/";
    return cwd; 
}
void set_cwd(string path) { cwd = path; }

// 🚀 新增：清理編輯鎖定
void cleanup_editor() {
    object ide_d = find_object("/secure/ide_d.c");
    if (ide_d) {
        ide_d->release_all_locks(this_object());
    }
}

// 🚀 新增：網路斷線處理
void net_dead() {
    cleanup_editor();
    save();
    remove_offline_body();
}

// 🚀 新增：物件銷毀處理 (由系統呼叫)
void on_destruct() {
    cleanup_editor();
}

string query_start_room() {
    if (background && BACKGROUND_DATA[background] && BACKGROUND_DATA[background]["start_room"]) {
        return BACKGROUND_DATA[background]["start_room"];
    }
    return START_ROOM;
}

// ── 登入初始化 ───────────────────────────────────────────
void setup() {
    if (!quests) quests = ([]);
    if (!muted_channels) muted_channels = ([]);
    if (!explored_rooms) explored_rooms = ([]);
    if (!last_bank_time) last_bank_time = time();
    init_aliases();
    set_heart_beat(1);
    enable_commands();

    if (role == "wizard" || role == "god") {
        enable_wizard();
    }

    if (!name) {
        set_name(user_id);
    }

    recalc_stats();
    if (!query("sp_initialized") && !is_dead) {
        if (sp <= 0) sp = max_sp;
        set("sp_initialized", 1);
    }

    // 🚀 新增：初始化 CWD (針對巫師與管理員)
    if ((role == "wizard" || role == "god") && (!cwd || cwd == "" || cwd == "/")) {
        string *wp = query_write_paths();
        if (wp && sizeof(wp) > 0) {
            cwd = wp[0];
        } else {
            cwd = "/";
        }
    }


	// 恢復背包物品
	call_other(this_object(), "restore_inventory");

    // 處理進入世界的位置
    if (last_location && last_location != "" && last_location != "/") {
        // 🚀 核心修正：如果上次地點在創界 (Genesis World) 或舊版遠端緩存，自動導向起始點
        // 確保玩家不會卡在創界或緩存目錄中登入
        if (strsrch(last_location, "/area/lm/") == 0 || strsrch(last_location, FS_CACHE_DIR) == 0) {
            last_location = query_start_room();
        }

        object loc = load_object(last_location);
        if (loc) {
            move_object(loc);
            loc->look_room(this_object());
        } else {
            move_to_start();
        }
    } else {
        move_to_start();
    }

    // 側欄「任務追蹤」面板：之後由任務引擎在狀態改變時更新
    if (userp(this_object())) {
        object ui_d = load_object("/daemon/ui_bridge_d.c");
        if (ui_d) ui_d->push_quest_list(this_object());
    }

    call_other(load_object("/cmds/cmd_help.c"), "do_help_list", this_object(), "");

    // 🚀 新增：發送 UI 初始化資訊給前端
    string l = query_lang();
    object lang_d = load_object("/secure/language_d.c");

    mapping socials = load_object("/secure/social_d.c")->get_ui_list();
    write(sprintf("{\"ui\": \"socials\", \"title\": \"%s\", \"data\": %s}", 
        lang_d->translate("label_actions", l), json_encode(socials)));

    mapping cmds = load_object("/secure/command_d.c")->query_categorized_commands(l);
    write(sprintf("{\"ui\": \"commands\", \"title\": \"%s\", \"data\": %s}", 
        lang_d->translate("label_commands", l), json_encode(cmds)));

    // 死亡後、復活前就離線的話，排定的復活已隨舊角色消失，這裡補上
    if (is_dead) revive();
}

mixed process_input(string input) {
    string verb, arg;
    
    input = trim(input);
    if (!input || input == "") return 0;
    string orig_input = input;

    // 🚀 支援以 ; 串接多個指令 (排除 alias 與 eval 設定指令本身)
    if (strsrch(input, ";") != -1 && strsrch(input, "alias ") != 0 && strsrch(input, "eval ") != 0) {
        string *cmds = explode(input, ";");
        foreach (string c in cmds) {
            c = trim(c);
            if (c && c != "") {
                command(c);
            }
        }
        return 1;
    }

    // 🚀 核心修正：展開別名 (Aliases)
    input = expand_alias(input);

    // 若別名展開後包含 ; 串接指令，亦逐一執行
    if (strsrch(input, ";") != -1 && strsrch(input, "alias ") != 0 && strsrch(input, "eval ") != 0) {
        string *cmds2 = explode(input, ";");
        foreach (string c2 in cmds2) {
            c2 = trim(c2);
            if (c2 && c2 != "") {
                command(c2);
            }
        }
        return 1;
    }

    // 1. 處理特殊符號指令 (如 ' 代表 say, : 代表 emote)
    if (substr(input, 0, 1) == "'") {
        verb = "'";
        arg = substr(input, 1, strlen(input) - 1);
        return ::process_input("say " + arg);
    } else if (substr(input, 0, 1) == ":") {
        verb = ":";
        arg = substr(input, 1, strlen(input) - 1);
        return ::process_input("emote " + arg);
    } 
    
    // 2. 呼叫基底類別處理 (含 command_d 呼叫)
    int res = ::process_input(input);
    if (!res && input != orig_input) {
        return input;
    }
    return res;
}

void move_to_start() {
    string start_path = query_start_room();
    object start = load_object(start_path);
    if (start) {
        move_object(start);
        start->look_room(this_object());
    } else {
        write("致命錯誤：找不到起始點 " + start_path + "\n");
    }
}

// ── 基本介面 ─────────────────────────────────────────────
void set_id(mixed i) { ::set_id(i); if (stringp(i)) user_id = i; }
string get_id() { return user_id; }
void set_password(string p) { password = p; }
string get_password() { return password; }
string query_role() { return role; }
string query_full_id() {
    if (full_id && full_id != "") return full_id;
    return user_id + "@" + FS_MUDLIB_ID;
}
void set_full_id(string fid) { full_id = fid; }
void set_role(string r) {
    if (r == "god" || r == "wizard" || r == "user") {
        role = r;
        if (role == "wizard" || role == "god") {
            enable_wizard();
        } else {
            disable_wizard();
        }
    }
}

void set_background(string b) { background = b; set("background", b); }
string query_background() { return background; }

int query_growth_affinity(string stat) {
    if (stat == "wis") stat = "spi";
    if (stat == "cha") stat = "per";
    if (background && BACKGROUND_DATA[background] && BACKGROUND_DATA[background]["growth_affinity"]) {
        mapping ga = BACKGROUND_DATA[background]["growth_affinity"];
        if (ga[stat]) return ga[stat];
    }
    return 100;
}

void set_guild(string g) { guild = g; }
string query_guild() { return guild; }
void set_guild_rank(string r) { guild_rank = r; }
string query_guild_rank() { return guild_rank; }
void set_lang(string l) { lang = l; }
string query_lang() { return lang; }
void add_guild_exp(int v) { guild_exp += v; }
void set_guild_exp(int v) { guild_exp = v; }
int query_guild_exp() { return guild_exp; }

// ── 訊息介面 ─────────────────────────────────────────

void receive(string msg) {
    write(msg);
}

string _t(string key) {
    string l = query_lang();
    if (!l || l == "" || l == "0") l = "en";
    object lang_d = load_object("/secure/language_d.c");
    if (!lang_d) return key;
    return lang_d->translate(key, l);
}

// ── 銀行系統介面 ─────────────────────────────────────────────
int query_bank_balance() { return bank_balance; }
void set_bank_balance(int v) { bank_balance = v; }
void add_bank_balance(int v) { bank_balance += v; if (bank_balance < 0) bank_balance = 0; }
int query_last_bank_time() { return last_bank_time; }
void set_last_bank_time(int v) { last_bank_time = v; }

void set_nickname(string n) { set_name(n); }

// ── 頻道管理 ─────────────────────────────────────────────
int is_channel_open(string ch) {
    if (!muted_channels) return 1;
    return !muted_channels[ch];
}
void set_channel_status(string ch, int open) {
    if (!muted_channels) muted_channels = ([]);
    if (open) m_delete(muted_channels, ch);
    else muted_channels[ch] = 1;
}
mapping query_muted_channels() { return muted_channels; }

void set_nature(string n) { nature = n; }
string query_nature() { return nature; }

// ── 任務系統介面 ─────────────────────────────────────────────
mapping query_quests() { return quests; }
void set_quest(string qid, mapping data) {
    if (!quests) quests = ([]);
    quests[qid] = data;
}
void update_quest_progress(string qid, string key, mixed val) {
    if (!quests[qid]) return;
    if (!quests[qid]["progress"]) quests[qid]["progress"] = ([]);
    quests[qid]["progress"][key] = val;
}
mapping query_quest(string qid) { return quests[qid]; }

// ── 寵物與坐騎介面 ─────────────────────────────────────────────
object query_pet() { return active_pet; }
void   set_pet(object ob) { active_pet = ob; }
int    query_riding() { return is_riding; }
void   set_riding(int v) { is_riding = v; }

// ── 地圖探索介面 ─────────────────────────────────────────────
mapping query_explored_rooms() { return explored_rooms; }
void record_exploration(string room_file) {
    if (!explored_rooms) explored_rooms = ([]);
    // room_file 已由 room.c 用 object_name(this_object()) 傳入，直接當 key 用
    explored_rooms[room_file] = 1;
}

string *query_write_paths() { return write_paths; }
void add_write_path(string p) {
    if (member_array(p, write_paths) == -1) {
        write_paths += ({ p });
    }
}
void remove_write_path(string p) {
    write_paths -= ({ p });
}

// ── 心跳 ─────────────────────────────────────────────────
int heart_beat_count = 0;
void heart_beat() {
    if (is_dead) return;
    
    // 執行戰鬥回合
    combat_heart_beat();

    // 🚀 每 5 個心跳 (約 10 秒) 進行一次非戰鬥慢速自然調息恢復與飲食自然消化，並刷新前端 UI
    heart_beat_count++;
    if (heart_beat_count >= 5) {
        heart_beat_count = 0;
        digest_food_water(10);
        if (!in_combat) {
            if (hp < max_hp) add("kee", 1 + stat_con / 3);
            if (mp < max_mp) add("sen", 1 + stat_spi / 3);
            if (sp < max_sp) add("sp", 2 + stat_per / 3);
        }
        object ui = load_object("/daemon/ui_bridge_d.c");
        if (ui) ui->push_char_view(this_object());
    }
}

// ── 死亡 ─────────────────────────────────────────────────
void on_death() {
    write("$RED$\n你感覺到世界在眼前漸漸模糊... 你死亡了。\n$NOR$");
    write("你的靈魂緩緩脫離了肉體，進入了一片純白的世界...\n\n");

    
    // 產生屍體
    object corpse = clone_object("/std/corpse.c");
    if (corpse) {
        corpse->set_owner(query_name());
        move_object(corpse, environment(this_object()));
    }

    // 死亡懲罰：遺失一部分金幣
    if (gold > 0) {
        int lost = gold / 5;
        gold -= lost;
        write("$YEL$你遺失了 " + sprintf("%d", lost) + " 枚金幣。\n$NOR$");
    }

    
    // 移至祈願所
    object prayer_room = load_object("/std/prayer_room.c");
    if (prayer_room) {
        move_object(prayer_room);
    }

    // 10 秒後復活 (對應屍體消失時間)
    call_out("revive", 10);
    save();
}

void revive() {
    write("$HIY$\n一陣溫暖的光芒包圍了你，你感覺到生命力正在重新注入靈魂...\n$NOR$");
    write("你在中央廣場睜開了眼睛。\n\n");

    // 恢復基礎狀態
    is_dead = 0;
    hp = max_hp / 2; // 復活時只有一半狀態
    mp = max_mp / 2;
    sp = max_sp / 2;
    set_heart_beat(1);

    // 回到起始點
    move_to_start();
    save();
}

string query_save_file() { return "/data/user/" + user_id; }

int save() {
	if (query_retired()) return 0;
	object *inv = all_inventory(this_object());
	saved_inventory = ({ });
	for (int i = 0; i < sizeof(inv); i++) {
		string filename = object_name(inv[i]);
		int pos = strsrch(filename, "#");
		if (pos != -1) {
			filename = substr(filename, 0, pos);
		}
		saved_inventory += ({ filename });
	}

    object env = environment(this_object());
    if (env) {
        last_location = object_name(env);
        int pos_env = strsrch(last_location, "#");
        if (pos_env != -1) {
            last_location = substr(last_location, 0, pos_env);
        }
    }

	int saved = save_object(query_save_file());
	// 清單只在寫檔時使用。留在線上的角色身上，之後的 setup() 會照著再複製一份物品
	saved_inventory = ({ });
	return saved;
}

int restore() { return restore_object(query_save_file()); }

void restore_inventory() {
	if (!sizeof(saved_inventory)) return;
	
	for (int i = 0; i < sizeof(saved_inventory); i++) {
		if (!saved_inventory[i] || saved_inventory[i] == "" || saved_inventory[i] == "/") continue;
		object ob = clone_object(saved_inventory[i]);
		if (ob) {
			move_object(ob, this_object());
		}
	}
	saved_inventory = ({ });
}

mapping query_aliases() { return aliases; }
void set_alias(string verb, string cmd) { aliases[verb] = cmd; }
void remove_alias(string verb) { m_delete(aliases, verb); }
string expand_alias(string input) {
    mixed ks = keys(aliases);
    if (!ks) { return input; }

    string verb;
    string rest;
    int sp = strsrch(input, " ");

    if (sp < 0) {
        verb = input;
        rest = "";
    } else {
        verb = substr(input, 0, sp);
        rest = substr(input, sp + 1, strlen(input) - sp - 1);
    }

    if (member_array(verb, ks) >= 0) {
        string expanded = aliases[verb];
        if (rest && rest != "") { expanded = expanded + " " + rest; }
        return expanded;
    }
    return input;
}

private mapping stat_entry(string key, mapping label, string group) {
    return ([ "key": key, "label": select_lang(label), "value": query_stat(key),
              "note": query_stat_train(key) + "/" + query_stat_train_req(key), "group": group ]);
}

private mapping social_entry(string key, mapping label, string value, string group) {
    return ([ "key": key, "label": select_lang(label), "value": value, "group": group ]);
}

// info 指令與角色面板顯示的內容（格式見 /daemon/ui_bridge_d.c）
mixed *query_status_entries(int detail) {
    string bg_key = query("background");
    string bg_name = select_lang(([ "en": "Commoner", "zh-TW": "一般凡人", "zh-CN": "一般凡人" ]));
    if (bg_key && BACKGROUND_DATA[bg_key]) bg_name = BACKGROUND_DATA[bg_key]["name"];

    mixed *list = ({
        ([ "key": "background", "label": select_lang(([ "en": "Background", "zh-TW": "身世背景", "zh-CN": "身世背景" ])), "value": bg_name ]),
        ([ "key": "level", "label": select_lang(([ "en": "Level", "zh-TW": "等級", "zh-CN": "等级" ])), "value": query_level(),
           "note": select_lang(([ "en": "Experience", "zh-TW": "歷練經驗", "zh-CN": "历练经验" ])) + ": " + query_exp() + " / " + query_exp_to_next() ]),
        ([ "key": "kee", "label": _t("label_hp") + "(kee)", "value": query_kee(), "max": query_max_kee() ]),
        ([ "key": "sen", "label": _t("label_mp") + "(sen)", "value": query_sen(), "max": query_max_sen() ]),
        ([ "key": "sp", "label": _t("label_sp") + "(sp)", "value": query_sp(), "max": query_max_sp() ]),
        ([ "key": "money", "label": _t("label_wealth"), "value": query_money_plain() ]),
        ([ "key": "atk", "label": select_lang(([ "en": "Attack", "zh-TW": "攻擊力", "zh-CN": "攻击力" ])), "value": query_attack() ]),
        ([ "key": "def", "label": select_lang(([ "en": "Defence", "zh-TW": "防禦力", "zh-CN": "防御力" ])), "value": query_defence() ])
    });

    string stats = select_lang(([ "en": "Six Attributes (training)", "zh-TW": "先天六維屬性 (鍛鍊進度)", "zh-CN": "先天六维属性 (锻炼进度)" ]));
    list += ({
        stat_entry("str", ([ "en": "Strength", "zh-TW": "臂力", "zh-CN": "臂力" ]), stats),
        stat_entry("con", ([ "en": "Constitution", "zh-TW": "根骨", "zh-CN": "根骨" ]), stats),
        stat_entry("int", ([ "en": "Insight", "zh-TW": "悟性", "zh-CN": "悟性" ]), stats),
        stat_entry("spi", ([ "en": "Spirit", "zh-TW": "靈性", "zh-CN": "灵性" ]), stats),
        stat_entry("dex", ([ "en": "Dexterity", "zh-TW": "靈巧", "zh-CN": "灵巧" ]), stats),
        stat_entry("per", ([ "en": "Perception", "zh-TW": "感知", "zh-CN": "感知" ]), stats)
    });

    // 戶籍查詢第一次呼叫時會開始計算入城時間，只能在玩家主動查看時進行
    if (!detail) return list;
    object city_d = find_object(CITY_D);
    if (!city_d) city_d = load_object(CITY_D);
    mapping residency = city_d ? city_d->check_user_residency(this_object()) : ([]);
    mapping tier = city_d ? city_d->query_social_tier(this_object()) : ([]);
    mapping quals = query_qualifications();
    string *held = ({});
    if (mapp(quals)) {
        foreach (string qk, mixed qv in quals) {
            if (qv) held += ({ qk });
        }
    }
    string social = select_lang(([ "en": "Standing and residency (able is not the same as entitled)",
        "zh-TW": "社會資格與法統居留（會做 ≠ 有資格做）", "zh-CN": "社会资格与法统居留（会做 ≠ 有资格做）" ]));
    list += ({
        social_entry("tier", ([ "en": "Social tier", "zh-TW": "社會階層", "zh-CN": "社会阶层" ]),
            (mapp(tier) && tier["tier_name"]) ? tier["tier_name"] : "一般凡人", social),
        social_entry("residency", ([ "en": "Residency", "zh-TW": "府城戶籍", "zh-CN": "府城户籍" ]),
            (mapp(residency) && residency["status"] == "formal_resident") ? HIG "正式立籍" NOR :
            ((mapp(residency) && residency["msg"]) ? residency["status"] : "邊陲未立籍"), social),
        social_entry("licence", ([ "en": "Licences", "zh-TW": "執業憑證", "zh-CN": "执业凭证" ]),
            sizeof(held) > 0 ? HIG + implode(held, ", ") + NOR : WHT "（尚無任何行會執照或官發度牒）" NOR, social)
    });
    return list;
}
