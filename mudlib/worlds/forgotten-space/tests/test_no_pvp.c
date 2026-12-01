// tests/test_no_pvp.c - 找得到玩家，但攻擊指令不能打玩家；治療類招式不受限

inherit "/std/test_case.c";

object attacker;
object victim;

object make_player(string name) {
    object ob = clone_object("/std/user.c");
    ob->set_id(name);
    ob->set_name(name);
    ob->set_role("god");
    // 攻擊指令要在可戰鬥的房間才會走到目標判斷
    move_object(ob, load_object("/tests/test_no_pvp.c"));
    return ob;
}

// 給足資源，招式才會走到目標判斷
void refill(object ob) {
    ob->set_kee(100000); ob->set_sen(100000); ob->set_sp(100000);
}

// 對照組：同樣的招式打木樁要打得到，否則上面的「沒受傷」不能代表防護有效
object make_dummy() {
    object ob = clone_object("/std/npc.c");
    ob->set_name("木樁");
    ob->set_id("dummy");
    ob->set_kee(100000); ob->set_sen(100000); ob->set_sp(100000);
    move_object(ob, environment(attacker));
    return ob;
}

void check_hits(string label, object dummy) {
    assert_true(attacker->query_combat_target() == dummy || dummy->query_combat_target() == attacker || dummy->query_hp() < 100000, label + " 打得到非玩家目標");
    attacker->stop_combat();
    dummy->stop_combat();
    destruct(dummy);
}

// 讓本物件充當可戰鬥的房間
int query_no_combat() { return 0; }
string query_short() { return "測試場"; }

void check_unhurt(string label, int hp) {
    assert_equal(hp, victim->query_hp(), label + " 不會傷到玩家");
    assert_true(!victim->query_combat_target() && !attacker->query_combat_target(), label + " 不會讓玩家進入戰鬥");
}

int run_tests() {
    set_test_name("不能攻擊玩家");
    attacker = make_player("pvpatk");
    victim = make_player("pvpvic");
    object here = environment(attacker);

    assert_true(present("pvpvic", here) == victim, "present() 能用帳號找到玩家");

    object pk_d = load_object("/secure/pk_d.c");
    assert_equal(1, pk_d->refuse_player_attack(attacker, victim), "玩家不可被攻擊");
    assert_equal(1, pk_d->refuse_player_attack(attacker, attacker), "不可攻擊自己");
    assert_equal(0, pk_d->refuse_player_attack(attacker, 0), "沒有目標時交給指令自己處理");

    refill(attacker);
    int hp = victim->query_hp();
    attacker->do_kill("pvpvic");
    check_unhurt("kill", hp);
    attacker->do_fireball("pvpvic");
    check_unhurt("fireball", hp);

    object combat_d = load_object("/secure/combat_d.c");
    mapping skills = combat_d->query_all_skills();
    foreach (string sid in keys(skills)) {
        if (skills[sid]["type"] == "support") continue;
        refill(attacker);
        combat_d->do_perform(attacker, sid, "pvpvic");
        check_unhurt("perform " + sid, hp);
    }

    refill(attacker);
    int own_hp = attacker->query_hp();
    attacker->do_fireball("pvpatk");
    assert_equal(own_hp, attacker->query_hp(), "fireball 不會傷到自己");

    object dummy = make_dummy();
    attacker->do_kill("dummy");
    check_hits("kill", dummy);
    refill(attacker);
    dummy = make_dummy();
    attacker->do_fireball("dummy");
    check_hits("fireball", dummy);
    foreach (string sid2 in keys(skills)) {
        if (skills[sid2]["type"] == "support") continue;
        refill(attacker);
        dummy = make_dummy();
        combat_d->do_perform(attacker, sid2, "dummy");
        check_hits("perform " + sid2, dummy);
    }

    destruct(attacker);
    destruct(victim);
    write("=== 測試完成：通過 " + pass_count + "，失敗 " + fail_count + " ===\n");
    return fail_count;
}
