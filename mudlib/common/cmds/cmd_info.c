// cmds/cmd_info.c - 角色狀態指令（所有世界共用）
//
// 只負責顯示：內容與順序來自角色的狀態清單（格式見 /daemon/ui_bridge_d.c）。
// 世界不覆寫本指令，改在角色上實作 query_status_entries()。

#include "/include/ansi.h"

inherit "/std/object.c";

string *query_verbs()   { return ({ "info", "score", "status", "sc" }); }
string query_category() { return select_lang(([ "en": "View", "zh-TW": "查看", "zh-CN": "查看" ])); }

private object bridge() {
    object ui = find_object("/daemon/ui_bridge_d.c");
    return ui ? ui : load_object("/daemon/ui_bridge_d.c");
}

int main(object me, string verb, string arg) {
    object ui = bridge();
    if (!ui) return 0;
    mixed *entries = ui->build_status_entries(me, 1);
    string name = to_string(function_exists("query_name", me) ? me->query_name() : me->query_short());
    string heading = select_lang(([ "en": "[Character]", "zh-TW": "【角色資訊】", "zh-CN": "【角色资讯】" ]));

    write("\n$HIW$" + heading + " " + name + "$NOR$\n");
    string group = "";
    foreach (mixed e in entries) {
        if (!mapp(e)) continue;
        string next_group = e["group"] ? e["group"] : "";
        if (next_group != group) {
            group = next_group;
            if (group != "") write("$CYN$── " + group + " ──$NOR$\n");
        }
        string line = sprintf("  %-10s : %s", to_string(e["label"]), to_string(e["value"]));
        if (e["max"] && e["max"] > 0) line += " / " + e["max"];
        if (e["note"]) line += " (" + e["note"] + ")";
        write(line + "$NOR$\n");
    }
    write("\n");

    if (is_web_client(me)) {
        ui->push_char_view(me);
        ui->push_cmd_list(me);
    }
    return 1;
}

string help() {
    return select_lang(([
        "en": "【Status】\n  info / score  Show your character's status.\n",
        "zh-TW": "【角色狀態】\n  info / score  查看角色目前的狀態。\n",
        "zh-CN": "【角色状态】\n  info / score  查看角色目前的状态。\n"
    ]));
}
