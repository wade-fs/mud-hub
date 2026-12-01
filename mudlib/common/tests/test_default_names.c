// tests/test_default_names.c - 平台帳號的預設角色名稱（/secure/default_names_d.c）
//
// 內建世界在自己的 cmds/admin/cmd_tests.c 列出本檔；_template 與新世界掃描 /tests 時自動帶入。

inherit "/std/test_case.c";

void create() {
    ::create();
    set_test_name("預設角色名稱");
}

int run_tests() {
    object d = load_object("/secure/default_names_d.c");
    assert_true(objectp(d), "預設名稱表可載入");

    assert_equal("菠蘿麵包", d->query_default_name("wade"), "wade 的預設名稱是菠蘿麵包");
    assert_equal(0, d->query_default_name("nobody_here"), "沒登記的帳號沒有預設名稱");
    assert_equal(0, d->query_default_name(""), "空帳號沒有預設名稱");
    assert_equal(0, d->query_default_name(0), "非字串不出錯");

    write("=== 測試完成：通過 " + pass_count + "，失敗 " + fail_count + " ===\n");
    return fail_count;
}
