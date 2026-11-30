// cmds/cmd_say.c - 共用說話指令（支援跨服廣播）

#include "/include/config.h"
#include "/include/ansi.h"

inherit "/std/object.c";

string *query_verbs()   { return ({ "say", "說", "'", "\"" }); }
string query_category() { return "Communication"; }

int main(object me, string verb, string arg) {
    if (!arg || arg == "") {
        write("說些什麼吧！\n");
        return 1;
    }

    object env = environment(me);
    if (!env) return 1;

    string player_name = to_string(me->query_name());
    if (!player_name || player_name == "" || player_name == "0") {
        player_name = to_string(me->query_short());
    }

    string local_msg = "$HIY$" + player_name + "$NOR$" + " 說道：" + arg + "\n";
    write("你說道：" + arg + "\n");
    tell_room(env, local_msg, ({ me }));

    return 1;
}

string help() {
    return "  say <訊息>   說話\n";
}
