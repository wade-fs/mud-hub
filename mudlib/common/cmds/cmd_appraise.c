// cmds/cmd_appraise.c - 鑑定物品

#include "/include/config.h"
#include "/include/ansi.h"

inherit "/std/object.c";

string *query_verbs() { return ({ "appraise", "identify" }); }
string query_category() {
    return select_lang(([ "en": "Item", "zh-TW": "物品", "zh-CN": "物品" ]));
}

int main(object me, string verb, string arg) { return do_appraise(me, arg); }

int do_appraise(object me, string arg) {
    if (!arg || arg == "") { write(_t("appraise_what") + "\n"); return 1; }
    object item = present(arg, me);
    if (!item) item = present(arg, environment(me));
    if (!item || userp(item)) { 
        string msg = _t("not_found");
        msg = replace_string(msg, "$arg", arg);
        write(msg + "\n");
        return 1; 
    }

    string msg = _t("appraising");
    msg = replace_string(msg, "$item", item->query_short());
    write(msg + "\n");
    
    if (item->query_identified() == 0) {
        write(_t("unidentified_err") + "\n");
        return 1;
    }

    string desc = "【" + _t("item_info") + "：" + item->query_name() + "】\n";
    desc += "  " + _t("type") + "：" + item->query_item_type() + "\n";
    int item_w = item->query_weight();
    if (item_w >= 1000) {
        string w_kg = sprintf("%d.%02d", item_w / 1000, (item_w % 1000) / 10);
        desc += "  " + _t("weight") + "：" + sprintf("%d", item_w) + "g (" + w_kg + "kg)\n";
    } else {
        desc += "  " + _t("weight") + "：" + sprintf("%d", item_w) + "g\n";
    }
    // 世界的角色有提供價值寫法（幣制）時照它顯示
    string worth = sprintf("%d", item->query_value()) + " " + _t("coin_gold");
    if (function_exists("query_value_text", me)) worth = me->query_value_text(item->query_value());
    desc += "  " + _t("value") + "：" + worth + "\n";
    desc += "  " + _t("durability") + "：" + sprintf("%d/%d", item->query_durability(), item->query_max_durability()) + "\n";
    desc += "  " + _t("lv_req") + "：" + sprintf("%d", item->query_level_req()) + "\n";

    if (item->query_item_type() == ITEM_WEAPON) {
        desc += "  " + _t("atk_bonus") + "：+" + sprintf("%d", item->query_attack()) + "\n";
        string attr = item->query_element();
        if (!attr || attr == "") attr = _t("none");
        desc += "  " + _t("attribute") + "：" + attr + "\n";
    } else if (item->query_item_type() == ITEM_ARMOUR) {
        desc += "  " + _t("def_bonus") + "：+" + sprintf("%d", item->query_defence()) + "\n";
        string slot_name = item->query_slot_name();
        if (!slot_name || slot_name == "") slot_name = item->query_slot();
        desc += "  " + _t("slot") + "：" + slot_name + "\n";
    }

    write(desc);
    return 1;
}

string help() { return load_object("/cmds/cmd_inventory.c")->help(); }
