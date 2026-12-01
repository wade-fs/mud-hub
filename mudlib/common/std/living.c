// std/living.c - 所有活物（玩家、NPC）的通用基底類別 (World-Agnostic)
// 移除特定小說硬編碼背景或六維限制，保留通用屬性容器

#include "/include/config.h"
#include "/include/ansi.h"

inherit "/std/container.c";
inherit "/std/interactive.c";

// ── 基本資料 ─────────────────────────────────────────────
string  race;
int     level;
int     exp;
int     exp_to_next;
int     money_balance;  // 貨幣（以最小單位計）
int     potential;      // 潛能點數
mapping skills;         // ([ "id": ([ "level": 1, "exp": 0 ]) ])

// ── 屬性（通用六維，可被世界層覆寫語義）────────────────────
int     stat_str;   // 力量
int     stat_con;   // 體質
int     stat_int;   // 智力
int     stat_spi;   // 精神
int     stat_dex;   // 敏捷
int     stat_per;   // 感知

// ── 動態三柱 ─────────────────────────────────────────────
int     max_hp;
int     hp;
int     max_mp;
int     mp;
int     max_sp;
int     sp;
int     attack;
int     defence;

// ── 裝備欄位 ─────────────────────────────────────────────
object  equip_weapon;
object  equip_head;
object  equip_body;
object  equip_hands;
object  equip_feet;
object  equip_shield;

// ── 狀態旗標 ─────────────────────────────────────────────
int     in_combat;
object  combat_target;
int     is_dead;

// ── 組隊 ─────────────────────────────────────────────────
object  leader;
object *followers;

int is_living() { return 1; }

void recalc_stats() {
    max_hp = 50 + stat_con * 5 + level * 10;
    max_mp = 20 + stat_spi * 3 + level * 5;
    max_sp = 30 + stat_dex * 2 + level * 5;
    attack  = stat_str * 2 + level * 3;
    defence = stat_con + level * 2;
    if (equip_weapon) attack += equip_weapon->query_attack();
    foreach (object armour in ({ equip_head, equip_body, equip_hands, equip_feet, equip_shield })) {
        if (armour) defence += armour->query_defence();
    }
    if (hp > max_hp) hp = max_hp;
    if (mp > max_mp) mp = max_mp;
    if (sp > max_sp) sp = max_sp;
}

void create() {
    ::create();
    name       = "無名氏";
    level      = 1;
    exp        = 0;
    exp_to_next = BASE_EXP_PER_LV;

    stat_str = 10; stat_con = 10;
    stat_int = 10; stat_spi = 10;
    stat_dex = 10; stat_per = 10;

    in_combat     = 0;
    combat_target = 0;
    is_dead       = 0;
    money_balance = 0;
    potential     = 0;
    skills        = ([]);
    followers     = ({});

    recalc_stats();
    hp = max_hp;
    mp = max_mp;
    sp = max_sp;
}

// ── 裝備 ────────────────────────────────────────────────
// 世界的角色有 equip() 才能使用 wear / wield / remove
int equip(object item) {
    if (!item) return 0;
    string slot = item->query_slot();
    if (slot == SLOT_WEAPON)      equip_weapon = item;
    else if (slot == SLOT_HEAD)   equip_head   = item;
    else if (slot == SLOT_BODY)   equip_body   = item;
    else if (slot == SLOT_HANDS)  equip_hands  = item;
    else if (slot == SLOT_FEET)   equip_feet   = item;
    else if (slot == SLOT_SHIELD) equip_shield = item;
    else return 0;
    recalc_stats();
    return 1;
}

int unequip_slot(string slot) {
    if (slot == SLOT_WEAPON)      equip_weapon = 0;
    else if (slot == SLOT_HEAD)   equip_head   = 0;
    else if (slot == SLOT_BODY)   equip_body   = 0;
    else if (slot == SLOT_HANDS)  equip_hands  = 0;
    else if (slot == SLOT_FEET)   equip_feet   = 0;
    else if (slot == SLOT_SHIELD) equip_shield = 0;
    else return 0;
    recalc_stats();
    return 1;
}

object query_equip(string slot) {
    if (slot == SLOT_WEAPON) return equip_weapon;
    if (slot == SLOT_HEAD)   return equip_head;
    if (slot == SLOT_BODY)   return equip_body;
    if (slot == SLOT_HANDS)  return equip_hands;
    if (slot == SLOT_FEET)   return equip_feet;
    if (slot == SLOT_SHIELD) return equip_shield;
    return 0;
}

// 物品離開身上（丟下、交給別人）後，卸下已經不在背包裡的裝備
void refresh_equipment() {
    object *inv = all_inventory(this_object());
    foreach (string slot in ({ SLOT_WEAPON, SLOT_HEAD, SLOT_BODY, SLOT_HANDS, SLOT_FEET, SLOT_SHIELD })) {
        object worn = query_equip(slot);
        if (worn && member_array(worn, inv) == -1) unequip_slot(slot);
    }
}

// ── 物品指令向角色取得的顯示內容 ─────────────────────────
string money_text(int amount) {
    object sd = find_object("/daemon/schema_d.c");
    if (!sd) sd = load_object("/daemon/schema_d.c");
    if (sd) return sd->format_money(amount);
    return amount + " 元";
}

// inventory 清單下方的內容
string query_inventory_summary() {
    int cur_w = query_contents_weight();
    int max_w = query_max_weight();
    int count = sizeof(all_inventory(this_object()));
    string cur_kg = sprintf("%d.%02d", cur_w / 1000, (cur_w % 1000) / 10);
    string max_kg = sprintf("%d.%d", max_w / 1000, (max_w % 1000) / 100);
    string line = select_lang(([
        "en":    "  -- Load: %dg / %dg (%skg / %skg)  Items: %d / %d --\n",
        "zh-TW": "  ── 負重：%dg / %dg (%skg / %skg)  件數：%d / %d ──\n",
        "zh-CN": "  ── 负重：%dg / %dg (%skg / %skg)  件数：%d / %d ──\n"
    ]));
    return sprintf(line, cur_w, max_w, cur_kg, max_kg, count, query_max_items())
        + select_lang(([ "en": "Money: ", "zh-TW": "財富：", "zh-CN": "财富：" ])) + money_text(money_balance) + "\n";
}

string query_overweight_message() {
    return select_lang(([
        "en":    "It is too heavy; you cannot carry any more.",
        "zh-TW": "這件物品太重了，你的負重已達上限，拿不動了。",
        "zh-CN": "这件物品太重了，你的负重已达上限，拿不动了。"
    ]));
}

// appraise 顯示的價值寫法
string query_value_text(int amount) { return money_text(amount); }

// ── 指令處理 ────────────────────────────────────────────
int process_input(string input) {
    string verb, arg;
    input = trim(input);
    if (!input || input == "") return 0;

    int sp_idx = strsrch(input, " ");
    if (sp_idx < 0) {
        verb = input;
        arg = 0;
    } else {
        verb = substr(input, 0, sp_idx);
        arg = substr(input, sp_idx + 1, strlen(input) - sp_idx - 1);
    }

    object cmd_d = load_object("/secure/command_d.c");
    if (cmd_d) {
        return cmd_d->execute(this_object(), verb, arg);
    }
    return 0;
}

// ── 設定與查詢 ──────────────────────────────────────────
void set_level(int v)        { level = v; recalc_stats(); }
int  query_level()           { return level; }
void set_race(string r)      { race = r; }
string query_race()          { return race; }
int  query_hp()              { return hp; }
int  query_max_hp()          { return max_hp; }
int  query_mp()              { return mp; }
int  query_max_mp()          { return max_mp; }
int  query_sp()              { return sp; }
int  query_max_sp()          { return max_sp; }
void set_hp(int v)           { if (v > max_hp) v = max_hp; if (v < 0) v = 0; hp = v; }
void set_mp(int v)           { if (v > max_mp) v = max_mp; if (v < 0) v = 0; mp = v; }
void set_sp(int v)           { if (v > max_sp) v = max_sp; if (v < 0) v = 0; sp = v; }
void add_hp(int v)           { set_hp(hp + v); }
void add_mp(int v)           { set_mp(mp + v); }
void add_sp(int v)           { set_sp(sp + v); }
int  query_attack()          { return attack; }
int  query_defence()         { return defence; }
int  query_money()           { return money_balance; }
void set_money(int v)        { money_balance = v; }
void add_money(int v)        { money_balance += v; }
void gain_potential(int v)   { if (v > 0) potential += v; }
int  query_potential()       { return potential; }
object query_leader()        { return leader; }
int  query_exp()             { return exp; }
int  query_in_combat()       { return in_combat; }
void set_in_combat(int v)    { in_combat = v; }
object query_combat_target() { return combat_target; }
void set_combat_target(object ob) { combat_target = ob; }
int  query_dead()            { return is_dead; }

void set_stat_str(int v)     { stat_str = v; recalc_stats(); }
void set_stat_con(int v)     { stat_con = v; recalc_stats(); }
void set_stat_int(int v)     { stat_int = v; recalc_stats(); }
void set_stat_spi(int v)     { stat_spi = v; recalc_stats(); }
void set_stat_dex(int v)     { stat_dex = v; recalc_stats(); }
void set_stat_per(int v)     { stat_per = v; recalc_stats(); }

int  query_stat_str()        { return stat_str; }
int  query_stat_con()        { return stat_con; }
int  query_stat_int()        { return stat_int; }
int  query_stat_spi()        { return stat_spi; }
int  query_stat_dex()        { return stat_dex; }
int  query_stat_per()        { return stat_per; }

// ── 技能 ────────────────────────────────────────────────
mapping query_skills()       { return skills; }
int query_skill_level(string sid) {
    if (!skills || !skills[sid]) return 0;
    return skills[sid]["level"] ? skills[sid]["level"] : 0;
}

// ── 經驗值 ──────────────────────────────────────────────
void gain_exp(int amount) {
    if (amount <= 0) return;
    exp += amount;
    while (exp >= exp_to_next) {
        exp -= exp_to_next;
        level++;
        exp_to_next = BASE_EXP_PER_LV * level;
        recalc_stats();
        hp = max_hp;
        mp = max_mp;
        sp = max_sp;
        write("{GRN}【升級】你升到了 " + level + " 級！{NOR}\n");
    }
}
