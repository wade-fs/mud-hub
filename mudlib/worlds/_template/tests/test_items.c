// tests/test_items.c - 範本的物品與裝備指令：撿起、裝備、鑑定、卸下、交給別人、丟下

inherit "/std/test_case.c";

object player;
object room;

void create() {
    ::create();
    set_test_name("_template 物品與裝備指令");
}

void run(string verb, string arg) {
    object cmdd = load_object("/secure/command_d.c");
    string file = cmdd->query_cmd_map()[verb];
    assert_true(stringp(file), "指令詞已登記: " + verb);
    if (stringp(file)) load_object(file)->main(player, verb, arg);
}

int run_tests() {
    player = clone_object("/std/user.c");
    player->set_id("item_tester");
    player->set_name("物品測試員", ({ "item_tester" }));
    player->set_role("player");

    room = load_object("/rooms/start");
    move_object(player, room);
    call_other(room, "spawn_items");
    object sword = present("sword", room);
    object robe = present("robe", room);
    assert_true(objectp(sword) && objectp(robe), "起點房間放了範本的武器與防具");

    // 房間裡有玩家時，撿東西不能因為比對到玩家而出錯
    run("get", "sword");
    run("take", "robe");
    assert_true(environment(sword) == player && environment(robe) == player, "get 與 take 都能撿起物品");

    int base_atk = player->query_attack();
    int base_def = player->query_defence();

    run("wield", "sword");
    run("wear", "robe");
    assert_equal(base_atk + 3, player->query_attack(), "wield 後攻擊力增加");
    assert_equal(base_def + 2, player->query_defence(), "wear 後防禦力增加");

    assert_true(strsrch(player->query_long(), sword->query_name()) != -1, "look 玩家列出身上的裝備");
    run("appraise", "sword");
    run("identify", "robe");

    string summary = player->query_inventory_summary();
    assert_true(strsrch(summary, "2000g") != -1, "清單下方顯示負重");

    run("remove", "robe");
    assert_equal(base_def, player->query_defence(), "remove 後防禦力還原");

    // 裝備中的物品丟下或交給別人，加成要一併取消
    run("drop", "sword");
    assert_equal(base_atk, player->query_attack(), "丟下裝備中的武器後攻擊力還原");
    assert_true(!player->query_equip("weapon"), "丟下後武器欄清空");

    run("wear", "robe");
    object dummy = clone_object("/std/npc.c");
    dummy->set_name("假人", ({ "dummy" }));
    move_object(dummy, room);
    run("give", "robe to dummy");
    assert_true(environment(robe) == dummy, "give 把物品交給對象");
    assert_equal(base_def, player->query_defence(), "交出穿著的防具後防禦力還原");

    // 裝備物件不存檔，讀檔後的數值要和身上的裝備一致
    run("get", "sword");
    run("wield", "sword");
    player->do_save();
    object again = clone_object("/std/user.c");
    again->set_id("item_tester");
    again->do_restore();
    assert_equal(base_atk, again->query_attack(), "讀檔後沒有殘留的裝備加成");
    assert_true(!again->query_equip("weapon"), "讀檔後武器欄是空的");

    // 背包物品會存檔：JSON 道具連同它的資料一起還原，裝備狀態不還原
    object restored = present("sword", again);
    assert_true(objectp(restored), "讀檔後背包裡的木劍還在");
    if (restored) {
        object saved_player = player;
        player = again;
        run("wield", "sword");
        player = saved_player;
        assert_equal(base_atk + 3, again->query_attack(), "還原的木劍保有 JSON 屬性，可以重新裝備");
        destruct(restored);
    }

    rm("/data/user/item_tester.o");
    destruct(again);
    destruct(dummy);
    destruct(sword);
    destruct(robe);
    destruct(player);

    write("=== 測試完成：通過 " + pass_count + "，失敗 " + fail_count + " ===\n");
    return fail_count;
}
