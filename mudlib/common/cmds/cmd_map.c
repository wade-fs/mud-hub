// /cmds/cmd_map.c - 小地圖
// 世界不覆寫本指令。地圖守護進程 /secure/map_d.c 提供：
//   string draw_map(object me, int range)        周邊小地圖（必要）
//   string draw_region_map(object me, string n)  指定區域地圖；不認得名稱回傳 0（選用）
//   string query_region_help()                   help 裡列出的區域名稱（選用）
#include "/include/ansi.h"

inherit "/std/object";

string *query_verbs() { return ({ "map" }); }

string query_category() {
    return select_lang(([ "en": "View", "zh-TW": "查看", "zh-CN": "查看" ]));
}

int main(object me, string verb, string arg) {
    object map_d = load_object("/secure/map_d.c");
    if (!map_d) {
        write(select_lang(([
            "en": "The map system is unavailable.\n",
            "zh-TW": "地圖系統暫不可用。\n",
            "zh-CN": "地图系统暂不可用。\n"
        ])));
        return 1;
    }

    int range = 2; // 預設 5x5
    if (arg && arg != "") {
        arg = trim(arg);
        if (function_exists("draw_region_map", map_d)) {
            string region = map_d->draw_region_map(me, arg);
            if (stringp(region)) {
                write(region);
                return 1;
            }
        }
        range = to_int(arg);
        if (range < 1) range = 1;
        if (range > 5) range = 5; // 限制最大範圍避免洗頻
    }

    write(map_d->draw_map(me, range));
    return 1;
}

string help() {
    string text = select_lang(([
        "en": "【Command】\n  map [range]    Show minimap around current location.\n  (Hint: range can be 1~5, default is 2, which is 5x5 vision)\n",
        "zh-TW": "【指令】\n  map [範圍]    顯示目前位置周邊的小地圖。\n  (提示：範圍可設定 1~5，預設為 2，即 5x5 的視野)\n",
        "zh-CN": "【指令】\n  map [范围]    显示目前位置周边的小地图。\n  (提示：范围可设定 1~5，默认为 2，即 5x5 的视野)\n"
    ]));
    object map_d = load_object("/secure/map_d.c");
    if (map_d && function_exists("query_region_help", map_d))
        text += map_d->query_region_help();
    return text;
}

int query_available() {
    return file_size("/secure/map_d.c") > 0 ? 1 : 0;
}
