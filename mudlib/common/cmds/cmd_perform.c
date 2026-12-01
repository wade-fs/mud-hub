// /cmds/cmd_perform.c
// 施展特殊招式指令

inherit "/std/object";

#include "/include/ansi.h"

int main(object me, string verb, string arg) {
    if (!arg || arg == "") {
        write(select_lang(([ "en": "What skill do you want to perform? Usage: perform <skill_id> [target]\n", "zh-TW": "你要施展什麼招式？用法：perform <招式ID> [目標]\n", "zh-CN": "你要施展什么招式？用法：perform <招式ID> [目标]\n" ])));
        return 1;
    }

    string sid, target;
    int sp = strsrch(arg, " ");
    if (sp == -1) {
        sid = arg;
        target = "";
    } else {
        sid = substr(arg, 0, sp);
        target = substr(arg, sp + 1, strlen(arg) - sp - 1);
    }

    return load_object("/secure/combat_d.c")->do_perform(me, sid, target);
}

// 說明裡的招式分類與範例屬於世界的戰鬥系統，由它提供
string help() {
    object combat_d = load_object("/secure/combat_d.c");
    if (combat_d && function_exists("query_perform_help", combat_d)) return combat_d->query_perform_help();
    return select_lang(([
        "en": "【Combat Command】\n  perform <skill> [target]    Perform a special technique.\n",
        "zh-TW": "【戰鬥指令】\n  perform <招式> [目標]    施展特殊招式。\n",
        "zh-CN": "【战斗指令】\n  perform <招式> [目标]    施展特殊招式。\n"
    ]));
}

string *query_verbs() {
    return ({ "perform" });
}

string query_category() {
    return select_lang(([ "en": "Combat", "zh-TW": "戰鬥", "zh-CN": "战斗" ]));
}

// 需要世界提供戰鬥系統
int query_available() { return file_size("/secure/combat_d.c") > 0 ? 1 : 0; }
