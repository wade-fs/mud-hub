// std/email_login.c - 建立新角色前的 email 認證（登入物件用 inherit 引入）
//
// 流程：輸入 email → 系統寄出六位數認證碼 → 回來貼上 → 通過後呼叫登入物件的
// email_verified(email) 繼續建角。一個 email 只能建立一個角色（對應表在各世界的
// 資料目錄）。已有角色存檔的玩家不經過這裡。
//
// 登入物件需提供：
//   string query_browser_lang()    目前選擇的語系
//   void email_verified(string e)  認證通過後的下一步
// 建角完成並存檔後，登入物件要呼叫 email_bind(verified_email, 角色 id)。

string email_candidate;   // 目前等待認證的地址
string email_account;     // 判斷保留名稱用的帳號名（平台帳號或世界帳號）
string verified_email;    // 認證通過的地址
int email_tries;          // 本次連線已嘗試的次數
int email_wrong;          // 目前這個認證碼輸入錯誤的次數

string query_verified_email() { return verified_email; }

string em3(string en, string tw, string cn) {
    string l = this_object()->query_browser_lang();
    if (l == "zh-TW") return tw;
    if (l == "zh-CN") return cn;
    return en;
}

void email_drop(string reason) {
    write(reason + "\n");
    destruct(this_object());
}

// 保留名稱（見 /secure/default_names_d.c）只給管理者信箱，管理者信箱也只給保留名稱
int email_policy_ok(string email) {
    string reserved = load_object("/secure/default_names_d.c")->query_default_name(email_account);
    return (reserved != 0) == (email_is_admin(email) != 0);
}

void email_prompt() {
    if (email_tries >= 8) {
        email_drop(em3("Too many attempts. Connection closed.",
            "嘗試次數過多，連線中斷。", "尝试次数过多，连线中断。"));
        return;
    }
    email_tries++;
    email_candidate = 0;
    write(em3("Enter your email address. A verification code will be sent to it: ",
        "請輸入您的 email，系統會寄出認證碼：", "请输入您的 email，系统会寄出认证码："));
    input_to("email_get_address");
}

void email_begin(string account) {
    email_account = account;
    email_tries = 0;
    verified_email = 0;
    write("\n" + em3("A new character needs a verified email address. Each email can have only one character.\n",
        "建立新角色需要認證 email，每個 email 只能建立一個角色。\n",
        "建立新角色需要认证 email，每个 email 只能建立一个角色。\n"));
    email_prompt();
}

void email_get_address(string input) {
    string addr = trim(input ? input : "");
    if (addr == "") {
        email_prompt();
        return;
    }
    string r = email_send_code(addr);
    if (r == "ok") {
        email_candidate = addr;
        email_wrong = 0;
        write(em3("A verification code was sent. Paste the 6 digits here (type 0 to use another address): ",
            "認證碼已寄出。請貼上信中的六位數字（輸入 0 改用其他 email）：",
            "认证码已寄出。请贴上信中的六位数字（输入 0 改用其他 email）："));
        input_to("email_get_code");
        return;
    }
    if (r == "unavailable") {
        email_drop(em3("Email verification is not available on this server, so new characters cannot be created.",
            "這台伺服器目前無法寄送認證信，暫時不能建立新角色。",
            "这台服务器目前无法寄送认证信，暂时不能建立新角色。"));
        return;
    }
    if (r == "taken") {
        write(em3("This email already has a character.\n", "這個 email 已經建立過角色了。\n", "这个 email 已经建立过角色了。\n"));
    } else if (r == "cooldown") {
        write(em3("A code was just sent. Please wait a minute before asking again.\n",
            "剛剛已經寄出認證碼，請等一分鐘再重寄。\n", "刚刚已经寄出认证码，请等一分钟再重寄。\n"));
    } else if (r == "limit") {
        write(em3("Too many codes were sent to this address. Try again later.\n",
            "寄給這個地址的認證碼次數太多，請稍後再試。\n", "寄给这个地址的认证码次数太多，请稍后再试。\n"));
    } else {
        write(em3("That is not a valid email address.\n", "email 格式不正確。\n", "email 格式不正确。\n"));
    }
    email_prompt();
}

void email_get_code(string input) {
    string code = trim(input ? input : "");
    if (code == "0") {
        email_prompt();
        return;
    }
    if (email_verify_code(email_candidate, code)) {
        if (!email_policy_ok(email_candidate)) {
            write(em3("This email cannot be used with this account.\n",
                "這個 email 不能用於這個帳號。\n", "这个 email 不能用于这个帐号。\n"));
            email_prompt();
            return;
        }
        verified_email = email_candidate;
        write(em3("Email verified.\n", "email 認證成功。\n", "email 认证成功。\n"));
        this_object()->email_verified(verified_email);
        return;
    }
    email_wrong++;
    if (email_wrong >= 5) {
        write(em3("Too many wrong codes. Please request a new one.\n",
            "認證碼錯誤次數過多，請重新寄送。\n", "认证码错误次数过多，请重新寄送。\n"));
        email_prompt();
        return;
    }
    write(em3("Wrong code. Enter it again (0 to use another address): ",
        "認證碼不正確，請再輸入一次（0 改用其他 email）：", "认证码不正确，请再输入一次（0 改用其他 email）："));
    input_to("email_get_code");
}
