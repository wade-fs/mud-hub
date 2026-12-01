// tests/test_shared_cmds.c - 各世界共用的指令：由 common 提供，世界只提供資料
//
// 內建世界在自己的 cmds/admin/cmd_tests.c 列出本檔；_template 與新世界掃描 /tests 時自動帶入。

inherit "/std/test_case.c";

object player;

void create() {
    ::create();
    set_test_name("共用指令");
}

// 指令詞有登記的話，執行它並回傳結果；世界沒有這個系統時回傳 -1
int run(string verb, string arg) {
    object cmdd = load_object("/secure/command_d.c");
    string file = cmdd->query_cmd_map()[verb];
    if (!stringp(file)) return -1;
    return load_object(file)->main(player, verb, arg);
}

int run_tests() {
    player = clone_object("/std/user.c");
    player->set_id("shared_tester");
    player->set_name("共用指令測試員", ({ "shared_tester" }));
    player->set_role("player");

    // time：有時間系統的世界必須登記，且不能出錯
    if (file_size("/secure/nature_d.c") > 0) {
        assert_equal(1, run("time", ""), "time 指令可執行");
    } else {
        assert_equal(-1, run("time", ""), "沒有時間系統的世界不登記 time");
    }

    // map：有地圖系統的世界必須登記；區域名稱與範圍數字都能執行
    if (file_size("/secure/map_d.c") > 0) {
        assert_equal(1, run("map", ""), "map 指令可執行");
        assert_equal(1, run("map", "3"), "map 接受範圍數字");
        assert_equal(1, run("map", "不存在的區域"), "map 不認得的名稱當作預設範圍");
        object map_d = load_object("/secure/map_d.c");
        if (function_exists("draw_region_map", map_d))
            assert_true(!map_d->draw_region_map(player, "不存在的區域"), "不認得的區域名稱回傳 0");
    } else {
        assert_equal(-1, run("map", ""), "沒有地圖系統的世界不登記 map");
    }

    destruct(player);
    return fail_count;
}
