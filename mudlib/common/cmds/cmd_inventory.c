// cmds/cmd_inventory.c - 背包與裝備指令：inventory / i / wear / wield / remove
// get、drop、give、appraise 各有自己的檔案，世界可個別排除

#include "/include/config.h"
#include "/include/ansi.h"

inherit "/std/object.c";

string *query_verbs() { return ({ "inventory", "i", "wear", "wield", "remove" }); }
string query_category() {
    return select_lang(([ "en": "Item", "zh-TW": "物品", "zh-CN": "物品" ]));
}

int main(object me, string verb, string arg) {
    switch (verb) {
        case "inventory":
        case "i":
            return do_inventory(me, arg);
        case "wear":
            return do_wear(me, arg);
        case "wield":
            return do_wield(me, arg);
        case "remove":
            return do_remove(me, arg);
    }
    return 0;
}

// 清單下方的內容（負重、財富等）由世界的角色提供
void write_summary(object me) {
    if (!function_exists("query_inventory_summary", me)) return;
    string text = me->query_inventory_summary();
    if (text && text != "") write(text);
}

int do_inventory(object me, string arg) {
    object *inv = all_inventory(me);
    if (!inv || sizeof(inv) == 0) {
        write(_t("inv_empty") + "\n");
        write_summary(me);
        return 1;
    }

    write(_t("inv_header") + "\n");
    foreach (object ob in inv) {
        write("  " + ob->query_short() + "\n");
    }

    write_summary(me);
    return 1;
}

int do_wear(object me, string arg) {
    if (!function_exists("equip", me)) {
        write(select_lang(([ "en": "This world has no equipment system.\n", "zh-TW": "這個世界沒有裝備系統。\n", "zh-CN": "这个世界没有装备系统。\n" ])));
        return 1;
    }

    if (!arg || arg == "") { write(_t("wear_what") + "\n"); return 1; }
    object item = present(arg, me);
    if (!item) { 
        string msg = _t("no_item_inv");
        msg = replace_string(msg, "$id", arg);
        write(msg + "\n");
        return 1; 
    }
    
    if (item->query_item_type() != ITEM_ARMOUR) {
        write(item->query_short() + " " + _t("not_armour_err") + "\n");
        return 1;
    }

    if (me->query_level() < item->query_level_req()) {
        string msg = _t("lv_req_err");
        msg = replace_string(msg, "$item", item->query_short());
        msg = replace_string(msg, "$lv", to_string(item->query_level_req()));
        write(msg + "\n");
        return 1;
    }

    if (!me->equip(item)) {
        write(_t("wear_fail") + " " + item->query_short() + "。\n");
        return 1;
    }
    string msg = _t("wear_success");
    msg = replace_string(msg, "$item", item->query_short());
    msg = replace_string(msg, "$def", to_string(item->query_defence()));
    write(msg + "\n");
    return 1;
}

int do_wield(object me, string arg) {
    if (!function_exists("equip", me)) {
        write(select_lang(([ "en": "This world has no equipment system.\n", "zh-TW": "這個世界沒有裝備系統。\n", "zh-CN": "这个世界没有装备系统。\n" ])));
        return 1;
    }

    if (!arg || arg == "") { write(_t("wield_what") + "\n"); return 1; }
    object item = present(arg, me);
    if (!item) { 
        string msg = _t("no_item_inv");
        msg = replace_string(msg, "$id", arg);
        write(msg + "\n");
        return 1; 
    }
    
    if (item->query_item_type() != ITEM_WEAPON) {
        write(item->query_short() + " " + _t("not_weapon_err") + "\n");
        return 1;
    }

    if (me->query_level() < item->query_level_req()) {
        string msg = _t("lv_req_err");
        msg = replace_string(msg, "$item", item->query_short());
        msg = replace_string(msg, "$lv", to_string(item->query_level_req()));
        write(msg + "\n");
        return 1;
    }

    if (!me->equip(item)) {
        write(_t("wield_fail") + " " + item->query_short() + "。\n");
        return 1;
    }
    string msg = _t("wield_success");
    msg = replace_string(msg, "$item", item->query_short());
    msg = replace_string(msg, "$atk", to_string(item->query_attack()));
    write(msg + "\n");
    return 1;
}

int do_remove(object me, string arg) {
    if (!function_exists("equip", me)) {
        write(select_lang(([ "en": "This world has no equipment system.\n", "zh-TW": "這個世界沒有裝備系統。\n", "zh-CN": "这个世界没有装备系统。\n" ])));
        return 1;
    }

    if (!arg || arg == "") { write(_t("remove_what") + "\n"); return 1; }
    mixed slots = ({"weapon", "head", "body", "hands", "feet", "shield"});
    int i;
    for (i = 0; i < sizeof(slots); i++) {
        object e = me->query_equip(slots[i]);
        if (e && e->id(arg)) {
            me->unequip_slot(slots[i]);
            string msg = _t("remove_success");
            msg = replace_string(msg, "$item", e->query_short());
            write(msg + "\n");
            return 1;
        }
    }
    string msg = _t("no_equip_inv");
    msg = replace_string(msg, "$id", arg);
    write(msg + "\n");
    return 1;
}

// 物品指令共用的說明；只列出這個世界登記了的指令
string help() {
    mapping cmds = load_object("/secure/command_d.c")->query_cmd_map();
    string text = select_lang(([ "en": "[Item Commands]\n", "zh-TW": "【物品指令】\n", "zh-CN": "【物品指令】\n" ]));
    text += select_lang(([
        "en":    "  inventory (i)   List what you carry\n  get <item>      Pick something up\n  drop <item>     Drop something\n",
        "zh-TW": "  inventory (i)   查看背包內容\n  get <物品>      撿起物品\n  drop <物品>     丟下物品\n",
        "zh-CN": "  inventory (i)   查看背包内容\n  get <物品>      捡起物品\n  drop <物品>     丢下物品\n"
    ]));
    if (cmds["give"]) text += select_lang(([ "en": "  give <item> to <target>  Hand something over\n", "zh-TW": "  give <物> to <人> 將物品交給對象\n", "zh-CN": "  give <物> to <人> 将物品交给对象\n" ]));
    text += select_lang(([
        "en":    "  wear <armour>   Put on armour\n  wield <weapon>  Wield a weapon\n  remove <gear>   Take off equipment\n",
        "zh-TW": "  wear <防具>     穿上防具\n  wield <武器>    裝備武器\n  remove <裝備>   卸下裝備\n",
        "zh-CN": "  wear <防具>     穿上防具\n  wield <武器>    装备武器\n  remove <装备>   卸下装备\n"
    ]));
    if (cmds["appraise"]) text += select_lang(([ "en": "  appraise <item> Examine its properties\n", "zh-TW": "  appraise <物品> 鑑定並查看詳細屬性\n", "zh-CN": "  appraise <物品> 鉴定并查看详细属性\n" ]));
    return text;
}
