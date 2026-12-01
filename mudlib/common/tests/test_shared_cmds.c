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

    // practice：有技能系統且提供 practice_skill() 的世界才登記；未學會的技能不能練
    object skill_d = file_size("/secure/skill_d.c") > 0 ? load_object("/secure/skill_d.c") : 0;
    if (skill_d && function_exists("practice_skill", skill_d)) {
        string *sids = keys(skill_d->query_all_skills());
        assert_true(sizeof(sids) > 0, "技能系統有技能");
        if (sizeof(sids) > 0) {
            assert_equal(1, run("practice", "沒有這種技能" + sids[0]), "不存在的技能只回覆訊息");
            assert_equal(0, player->query_skill(sids[0]), "還沒學會的技能等級為 0");
            assert_equal(1, run("practice", sids[0]), "未學會的技能不能練，只回覆訊息");
            assert_equal(0, player->query_skill(sids[0]), "未學會的技能練習後等級仍為 0");
            player->improve_skill(sids[0], 1);
            int before = player->query_skill(sids[0]);
            assert_equal(1, run("practice", sids[0]), "已學會的技能可練習");
            assert_true(player->query_skill(sids[0]) >= before, "練習後技能等級不會下降");
        }
    } else {
        assert_equal(-1, run("practice", ""), "沒有 practice_skill() 的世界不登記 practice");
    }

    // quest：所有世界都登記；清單、不認得的子指令、不存在的任務都不能出錯
    assert_equal(1, run("quest", ""), "quest 可執行");
    assert_equal(1, run("quests", "list"), "quest list 可執行");
    assert_equal(1, run("quest", "info 不存在的任務"), "quest info 找不到任務只回覆訊息");
    assert_equal(1, run("quest", "亂打"), "quest 不認得的子指令只回覆訊息");

    // gather：不需要特定系統，所有世界都登記；沒有目標、找不到目標、屍體都不能出錯
    object room = clone_object("/std/room.c");
    move_object(player, room);
    assert_equal(1, run("gather", ""), "gather 不帶參數只顯示用法");
    assert_equal(1, run("gather", "不存在的東西"), "gather 找不到目標只回覆訊息");
    if (file_size("/std/corpse.c") > 0) {
        object corpse = clone_object("/std/corpse.c");
        corpse->set_name("測試屍體", ({ "test corpse", "corpse" }));
        corpse->set_harvest_data(([ "chance": 100, "file": "/std/item.c" ]));
        move_object(corpse, room);
        assert_equal(1, run("gather", "corpse"), "gather 可剝取屍體");
        assert_equal(0, sizeof(corpse->query_harvest_data()), "剝取後屍體的物資清空");
        assert_equal(1, run("gather", "corpse"), "再採一次只回覆訊息");
        destruct(corpse);
    }
    destruct(room);

    destruct(player);
    return fail_count;
}
