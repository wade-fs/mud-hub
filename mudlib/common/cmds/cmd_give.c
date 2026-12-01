// cmds/cmd_give.c - 把物品交給對象

#include "/include/config.h"
#include "/include/ansi.h"

inherit "/std/object.c";

string *query_verbs() { return ({ "give" }); }
string query_category() {
    return select_lang(([ "en": "Item", "zh-TW": "物品", "zh-CN": "物品" ]));
}

int main(object me, string verb, string arg) { return do_give(me, arg); }

int do_give(object me, string arg) {
    if (!arg || arg == "") {
        write(select_lang(([ "en": "Give what to whom? Usage: give <item> to <target>\n", "zh-TW": "你想把什麼東西給誰？用法：give <物品> to <對象>\n", "zh-CN": "你想把什么东西给谁？用法：give <物品> to <对象>\n" ])));
        return 1;
    }

    string item_id, target_id;
    if (sscanf(arg, "%s to %s", item_id, target_id) != 2 &&
        sscanf(arg, "%s %s", item_id, target_id) != 2) {
        write(select_lang(([ "en": "Usage: give <item> to <target>\n", "zh-TW": "格式錯誤。用法：give <物品> to <對象>\n", "zh-CN": "格式错误。用法：give <物品> to <对象>\n" ])));
        return 1;
    }

    object target = present(target_id, environment(me));
    if (!target) {
        write(select_lang(([ "en": "There is no '" + target_id + "' here.\n", "zh-TW": "這裡沒有「" + target_id + "」。\n", "zh-CN": "这里没有「" + target_id + "」。\n" ])));
        return 1;
    }

    object item = present(item_id, me);
    if (!item) {
        write(select_lang(([ "en": "You do not have '" + item_id + "'.\n", "zh-TW": "你身上沒有「" + item_id + "」。\n", "zh-CN": "你身上没有「" + item_id + "」。\n" ])));
        return 1;
    }

    if (item->query("equipped")) {
        write(select_lang(([ "en": "Remove it before giving it away.\n", "zh-TW": "你必須先卸下裝備才能給人。\n", "zh-CN": "你必须先卸下装备才能给人。\n" ])));
        return 1;
    }

    // 構建交付事件資料（在 accept_object 銷毀前預先擷取物件特徵）
    mapping deliver_data = ([
        "npc": target->query_key_id(),
        "npc_obj": target,
        "item": item,
        "item_id": item->query_key_id(),
        "item_file": base_name(item),
        "item_name": item->query_name()
    ]);

    // 呼叫目標的 accept_object 判定
    if (function_exists("accept_object", target)) {
        if (target->accept_object(me, item)) {
            check_equipment(me);
            object qe = find_object("/daemon/quest_engine_d.c");
            if (!qe) qe = load_object("/daemon/quest_engine_d.c");
            if (qe) {
                qe->trigger_event(me, "deliver", deliver_data);
            }
            return 1;
        }
    }

    // 若 NPC 未自訂 accept_object，嘗試由任務引擎推進 deliver 步驟
    object qe = find_object("/daemon/quest_engine_d.c");
    if (!qe) qe = load_object("/daemon/quest_engine_d.c");
    if (qe) {
        if (qe->trigger_event(me, "deliver", deliver_data)) {
            tell_object(me, given_message(item, target));
            destruct(item);
            check_equipment(me);
            return 1;
        }
    }

    if (item->move(target)) {
        check_equipment(me);
        tell_object(me, given_message(item, target));
        tell_object(target, select_lang(([ "en": me->query_name() + " gives you " + item->query_short() + ".\n", "zh-TW": me->query_name() + "給了你一" + unit_of(item) + item->query_short() + "。\n", "zh-CN": me->query_name() + "给了你一" + unit_of(item) + item->query_short() + "。\n" ])));
        tell_room(environment(me), select_lang(([ "en": me->query_name() + " gives something to " + target->query_name() + ".\n", "zh-TW": me->query_name() + "給了" + target->query_name() + "一些東西。\n", "zh-CN": me->query_name() + "给了" + target->query_name() + "一些东西。\n" ])), ({ me, target }));
        return 1;
    }

    write(select_lang(([ "en": "You cannot give it to them.\n", "zh-TW": "無法將物品交給對方。\n", "zh-CN": "无法将物品交给对方。\n" ])));
    return 1;
}

// 交出裝備中的物品時要一併卸下（角色有支援才做）
void check_equipment(object me) {
    if (function_exists("refresh_equipment", me)) me->refresh_equipment();
}

string unit_of(object item) {
    return item->query("unit") ? item->query("unit") : "個";
}

string given_message(object item, object target) {
    return select_lang(([ "en": "You give " + item->query_short() + " to " + target->query_name() + ".\n", "zh-TW": "你將一" + unit_of(item) + item->query_short() + "交給了" + target->query_name() + "。\n", "zh-CN": "你将一" + unit_of(item) + item->query_short() + "交给了" + target->query_name() + "。\n" ]));
}

string help() { return load_object("/cmds/cmd_inventory.c")->help(); }
