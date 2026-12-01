// cmds/cmd_drop.c - 放下物品

#include "/include/config.h"
#include "/include/ansi.h"

inherit "/std/object.c";

string *query_verbs() { return ({ "drop" }); }
string query_category() {
    return select_lang(([ "en": "Item", "zh-TW": "物品", "zh-CN": "物品" ]));
}

int main(object me, string verb, string arg) { return do_drop(me, arg); }

int do_drop(object me, string arg) {
    if (!arg || arg == "") { write(_t("drop_what") + "\n"); return 1; }
    object item = present(arg, me);
    if (!item) {
        string msg = _t("no_item_inv");
        msg = replace_string(msg, "$id", arg);
        write(msg + "\n");
        return 1;
    }

    if (item->query_no_drop()) {
        write(item->query_short() + " " + _t("no_drop_err") + "\n");
        return 1;
    }

    object here = environment(me);
    if (move_object(item, here)) {
        check_equipment(me);
        me->save(); // 立即存檔
        string msg = _t("drop_success");
        msg = replace_string(msg, "$item", item->query_short());
        write(msg + "\n");
        
        load_object("/secure/language_d.c")->broadcast_event(here, "say_drop", ([ "$name": me, "$item": item ]));
        refresh_room_view(me);
    } else {
        write(_t("drop_fail") + "\n");
    }
    return 1;
}

// 丟掉裝備中的物品時要一併卸下（角色有支援才做）
void check_equipment(object me) {
    if (function_exists("refresh_equipment", me)) me->refresh_equipment();
}

// 物品移動後更新側欄的場景資料（介面服務沒載入就略過）
void refresh_room_view(object me) {
    object ui = find_object("/daemon/ui_bridge_d.c");
    if (ui) ui->push_room_view(me);
}

string help() { return load_object("/cmds/cmd_inventory.c")->help(); }
