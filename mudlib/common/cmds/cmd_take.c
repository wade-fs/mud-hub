// cmds/cmd_take.c - take 是 get 的同義詞；不要這個詞的世界在 exclude_cmds 排除本檔

#include "/include/config.h"
#include "/include/ansi.h"

inherit "/std/object.c";

string *query_verbs() { return ({ "take" }); }
string query_category() {
    return select_lang(([ "en": "Item", "zh-TW": "物品", "zh-CN": "物品" ]));
}

int main(object me, string verb, string arg) {
    return load_object("/cmds/cmd_get.c")->main(me, "get", arg);
}

string help() { return load_object("/cmds/cmd_inventory.c")->help(); }
