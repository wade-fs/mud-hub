// cmds/cmd_get.c - 撿起物品、從容器拿取

#include "/include/config.h"
#include "/include/ansi.h"

inherit "/std/object.c";

string *query_verbs() { return ({ "get" }); }
string query_category() {
    return select_lang(([ "en": "Item", "zh-TW": "物品", "zh-CN": "物品" ]));
}

int main(object me, string verb, string arg) { return do_get(me, arg); }

int do_get(object me, string arg) {
    if (!arg || arg == "") { write(_t("get_what") + "\n"); return 1; }

    object container = environment(me);
    string item_id, cont_id;

    // 支援 get item from container (使用新版 sscanf 支援)
    if (sscanf(arg, "%s from %s", item_id, cont_id) == 2) {
        container = present(cont_id, environment(me));
        if (!container) container = present(cont_id, me);
        
        if (!container) {
            string msg = _t("no_container");
            msg = replace_string(msg, "$id", cont_id);
            write(msg + "\n");
            return 1;
        }
        if (userp(container)) {
            write(select_lang(([ "en": "You cannot take things from a player.\n", "zh-TW": "你不能從玩家身上拿東西。\n", "zh-CN": "你不能从玩家身上拿东西。\n" ])));
            return 1;
        }
        if (container->query_closed()) {
            write(container->query_short() + " " + _t("is_closed") + "\n");
            return 1;
        }
    } else {
        item_id = arg;
    }

    object item = present(item_id, container);
    if (!item) {
        string loc_name = _t("here");
        if (container != environment(me)) {
            loc_name = container->query_short();
        }
        string msg = _t("no_item_here");
        msg = replace_string(msg, "$loc", loc_name);
        msg = replace_string(msg, "$id", item_id);
        write(msg + "\n");
        return 1;
    }

    if (living(item)) {
        write(_t("get_living_err") + "\n");
        return 1;
    }

    if (item->query_no_get()) {
        write(item->query_short() + " " + _t("too_heavy_err") + "\n");
        return 1;
    }

    // 🚀 新增：檢查屍體歸屬 (Loot Binding)
    if (function_exists("query_team_owner", container)) {
        string owner_tid = container->query_team_owner();
        if (owner_tid && owner_tid != "") {
            object my_leader = me->query_leader();
            string my_tid;
            if (my_leader) {
                my_tid = my_leader->get_id();
            } else {
                my_tid = me->get_id();
            }
            
            if (my_tid != owner_tid) {
                write("$HIR$" + _t("loot_protected_err") + "$NOR$" + "\n");
                return 1;
            }
        }
    }

    if (!me->can_receive(item)) {
        // 世界的角色有提供超重說明時才另外顯示
        if (me->query_receive_error(item) == 4 && function_exists("query_overweight_message", me)) {
            write(me->query_overweight_message() + "\n");
        } else {
            write(_t("inv_full_err") + "\n");
        }
        return 1;
    }

    // 🚀 跑屍機制：如果從自己的屍體撿東西
    if (strsrch(object_name(container), "/std/corpse.c") != -1) {
        mapping penalty = container->query_penalty_data();
        if (penalty && penalty["owner"] == me->get_id()) {
            int back_exp = penalty["exp"] / 2;
            int back_pot = penalty["pot"] / 2;
            if (back_exp > 0 || back_pot > 0) {
                me->gain_exp(back_exp);
                me->gain_potential(back_pot);
                write("$HIY$" + _t("corpse_run_success") + "$NOR$" + "\n");
                // 清除屍體上的懲罰紀錄，避免重複領取
                container->set_penalty_data(([]));
            }
        }
    }

    // 🚀 新增：錢袋處理
    if (item->query_money_value() > 0) {
        int m = item->query_money_value();
        me->add_money(m);
        string msg = _t("get_money");
        msg = replace_string(msg, "$m", to_string(m));
        write("$HIG$" + msg + "$NOR$" + "\n");
        destruct(item);
        refresh_room_view(me);
        return 1;
    }

    if (move_object(item, me)) {
        me->save(); // 立即存檔
        string from_name = _t("ground");
        if (container != environment(me)) {
            from_name = container->query_short();
        }
        string msg = _t("get_success");
        msg = replace_string(msg, "$from", from_name);
        msg = replace_string(msg, "$item", item->query_short());
        write(msg + "\n");
        
        load_object("/secure/language_d.c")->broadcast_event(environment(me), "say_get", ([ "$name": me, "$item": item ]));
        refresh_room_view(me);
    } else {
        write(_t("get_fail") + "\n");
    }
    return 1;
}

// 物品移動後更新側欄的場景資料（介面服務沒載入就略過）
void refresh_room_view(object me) {
    object ui = find_object("/daemon/ui_bridge_d.c");
    if (ui) ui->push_room_view(me);
}

string help() { return load_object("/cmds/cmd_inventory.c")->help(); }
