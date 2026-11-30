// /cmds/cmd_p2p.c
// 跨服聊天指令

#include "/include/ansi.h"

inherit "/std/object";

int main(object me, string verb, string arg) {
    if (!arg || arg == "") {
        write("用法：fs <訊息>\n");
        return 1;
    }

    // 寄件者名稱由 Driver 取自玩家物件
    if (!federation_chat(arg)) {
        write("跨服訊息未能送出，請稍後再試。\n");
    }
    return 1;
}

string help() {
    return "【指令】\n" +
           "  fs <訊息>    在跨服頻道發送訊息（內容只會以文字顯示）。\n";
}

string *query_verbs() {
    return ({ "fs", "interstellar" });
}

string query_category() {
    return select_lang(([ "en": "Interstellar Network", "zh-TW": "星際網路", "zh-CN": "星际网络" ]));
}
