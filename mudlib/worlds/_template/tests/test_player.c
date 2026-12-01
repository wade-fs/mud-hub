// tests/test_player.c - 範本的角色：名稱、生物判定、背包存檔

inherit "/std/test_case.c";

void create() {
    ::create();
    set_test_name("_template 角色基本設定");
}

int run_tests() {
    // 沒有自訂建立流程時，新角色以帳號名稱為名，不是預設的「無名氏」
    object fresh = clone_object("/std/user.c");
    fresh->set_id("player_tester");
    assert_equal("player_tester", fresh->query_name(), "新角色的名稱是帳號名稱");
    assert_true(living(fresh) ? 1 : 0, "角色是生物 (living)");

    // 舊存檔的名稱還是預設值，讀檔後要補上
    fresh->set_name("無名氏", 0);
    fresh->do_save();
    object again = clone_object("/std/user.c");
    again->set_id("player_tester");
    assert_true(again->do_restore() ? 1 : 0, "讀得到存檔");
    assert_equal("player_tester", again->query_name(), "舊存檔讀檔後名稱補成帳號名稱");

    // 背包存檔：一般檔案型物品記檔名；離線時角色與身上的物品物件都會移除，重新登入再依存檔建立
    object coin = clone_object("/std/item.c");
    move_object(coin, again);
    again->do_save();
    again->net_dead();

    object third = clone_object("/std/user.c");
    third->set_id("player_tester");
    third->do_restore();
    assert_equal(1, sizeof(all_inventory(third)), "重新登入後背包物品還原");

    assert_equal(fresh->query_name(), fresh->query_short(), "房間清單裡的玩家以名字顯示");

    // 看別人：沒有自訂描述時顯示名字，穿著裝備時列出裝備名稱
    string desc = fresh->query_long();
    assert_true(strsrch(desc, fresh->query_name()) != -1, "look 玩家顯示名字");
    assert_true(strsrch(desc, "沒有描述的東西") == -1, "look 玩家不再顯示預設的空描述");

    rm("/data/user/player_tester.o");
    foreach (object ob in all_inventory(third)) destruct(ob);
    destruct(third);
    destruct(fresh);

    write("=== 測試完成：通過 " + pass_count + "，失敗 " + fail_count + " ===\n");
    return fail_count;
}
