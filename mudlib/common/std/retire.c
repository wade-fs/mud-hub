// /std/retire.c
// 角色退場（suicide）。角色檔繼承這個檔案。
// 存檔只有角色物件自己能搬移（見 /secure/valid.c），所以放在角色身上而不是指令裡

// 底線開頭的變數不會寫進存檔
int _retired;

// 退場後的角色不可再存檔，否則舊角色會被寫回來。角色的存檔函式要檢查它
int query_retired() { return _retired; }

// 把存檔移到備份區，並在 3 秒後回到登入畫面。成功回傳備份路徑，
// 失敗回傳空字串（存檔維持原狀）。只能由玩家本人的動作觸發
string retire_save() {
    if (_retired || this_player() != this_object()) return "";
    string backup = "/data/backup/user/" + get_id() + "_" + strftime("%Y%m%d_%H%M%S") + ".o";
    if (!rename(query_save_file() + ".o", backup)) return "";
    _retired = 1;
    // 角色已退場：登記的 email 釋出，可以再建新角色
    email_release(get_id());
    call_out("return_to_login", 3);
    return backup;
}

// 把連線交還登入流程。排程必須掛在角色自己身上：引擎執行它時以這個角色的連線
// 作為目前玩家，結束後還原；掛在沒有連線的物件上，exec 之後的玩家身分會殘留。
// 期間已經斷線的話，只清掉角色物件
void return_to_login() {
    if (!_retired) return;
    object login_ob = clone_object("/std/login.c");
    if (login_ob) {
        if (exec(login_ob, this_object())) login_ob->logon();
        else destruct(login_ob);
    }
    destruct(this_object());
}
