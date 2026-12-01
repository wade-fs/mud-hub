// /cmds/cmd_time.c - 查看遊戲時間與天氣
// 世界不覆寫本指令。時間系統（/secure/nature_d.c）有 query_time_report(object me)
// 就整份顯示；沒有的話，只顯示它提供的天氣字串與總分鐘數。

#include "/include/ansi.h"

inherit "/std/object";

string *query_verbs() { return ({ "time" }); }
string query_category() { return select_lang(([ "en": "View", "zh-TW": "查看", "zh-CN": "查看" ])); }

int main(object me, string verb, string arg) {
    object nature_d = load_object("/secure/nature_d.c");
    if (!nature_d) {
        write(select_lang(([ "en": "The time system is unavailable.\n", "zh-TW": "時間系統不可用。\n", "zh-CN": "时间系统不可用。\n" ])));
        return 1;
    }

    if (function_exists("query_time_report", nature_d)) {
        write(nature_d->query_time_report(me));
        return 1;
    }

    if (function_exists("query_weather_string", nature_d))
        write(_t("current_game_time") + "：" + nature_d->query_weather_string() + "\n");
    if (function_exists("query_game_time", nature_d))
        write(_t("total_game_minutes") + "：" + nature_d->query_game_time() + "\n");
    return 1;
}

string help() {
    return select_lang(([
        "en": "【Command】\n  time    Show the current game time and weather.\n",
        "zh-TW": "【指令】\n  time    查看目前的遊戲時間與天氣。\n",
        "zh-CN": "【指令】\n  time    查看目前的游戏时间与天气。\n"
    ]));
}

int query_available() { return file_size("/secure/nature_d.c") > 0 ? 1 : 0; }
