// tests/test_email_verify.c - 建角用的 email 認證 efun：寄碼、驗證、一人一角、保留信箱
//
// 測試模式（MUD_TEST_MODE=1）的伺服器使用記憶體信箱，管理者信箱為 admin@example.test。
// 內建世界在自己的 cmds/admin/cmd_tests.c 列出本檔；_template 與新世界掃描 /tests 時自動帶入。

inherit "/std/test_case.c";

void create() {
    ::create();
    set_test_name("email 認證");
}

int run_tests() {
    string mail = "player1@example.test";

    assert_equal("invalid", email_send_code("not-an-email"), "格式錯誤的地址被拒絕");
    assert_equal("ok", email_send_code(mail), "寄出認證碼");
    assert_equal("cooldown", email_send_code(mail), "短時間內不能重寄");

    string code = email_test_code(mail);
    assert_equal(6, strlen(code), "測試信箱取得六位數認證碼");

    assert_equal(0, email_verify_code(mail, "abcdef"), "錯誤的認證碼不通過");
    assert_equal(0, email_verify_code("other@example.test", code), "認證碼不能拿給別的地址用");
    assert_equal(1, email_verify_code(mail, code), "正確的認證碼通過");
    assert_equal(0, email_verify_code(mail, code), "認證碼只能用一次");

    // 一個 email 只能建立一個角色；+標籤與大小寫視為同一個信箱
    assert_equal("", email_owner(mail), "尚未建角時沒有登記");
    assert_equal(1, email_bind(mail, "email_tester"), "登記 email → 角色");
    assert_equal("email_tester", email_owner("Player1+x@Example.Test"), "同一信箱以正規化比對");
    assert_equal(0, email_bind(mail, "another_char"), "已登記的 email 不能再綁給別的角色");
    assert_equal("taken", email_send_code("PLAYER1+again@example.test"), "已有角色的 email 不再寄碼");

    assert_equal(1, email_release("email_tester"), "角色退場後釋出 email");
    assert_equal("", email_owner(mail), "釋出後沒有登記");

    // 管理者信箱
    assert_equal(1, email_is_admin("admin@example.test"), "管理者信箱");
    assert_equal(1, email_is_admin("ADMIN+tag@example.test"), "管理者信箱也以正規化比對");
    assert_equal(0, email_is_admin(mail), "一般信箱不是管理者");
    assert_equal(0, email_is_admin("not-an-email"), "格式錯誤不是管理者");

    write("=== 測試完成：通過 " + pass_count + "，失敗 " + fail_count + " ===\n");
    return fail_count;
}
