// std/login.c - 通用登入物件 (World-Agnostic)
// 世界層可覆寫此檔案以自訂登入介面（歡迎畫面、語言選項等）

#include "/include/config.h"
#include "/include/ansi.h"

inherit "/std/object.c";
inherit "/std/email_login.c";

string current_id;
string current_pass;
string browser_lang;

void create() {
    ::create();
}

void set_browser_lang(string lang) { browser_lang = lang; }
string query_browser_lang()        { return browser_lang; }

string _t(string key) {
    string l = browser_lang ? browser_lang : "en";
    return load_object("/secure/language_d.c")->translate(key, l);
}

string resolve_start_room() {
    mapping mf = query_world_manifest();
    if (mapp(mf) && stringp(mf["start_room"]) && mf["start_room"] != "") {
        return mf["start_room"];
    }
    return START_ROOM;
}

void send_ui_init(string l) {
    object lang_d = load_object("/secure/language_d.c");
    object social_d = load_object("/secure/social_d.c");
    object cmd_d = load_object("/secure/command_d.c");

    if (social_d) {
        mapping socials = social_d->get_ui_list();
        write(sprintf("{\"ui\": \"socials\", \"title\": \"%s\", \"data\": %s}",
            lang_d ? lang_d->translate("label_actions", l) : "Socials", json_encode(socials)));
    }
    if (cmd_d) {
        mapping cmds = cmd_d->query_categorized_commands(l);
        write(sprintf("{\"ui\": \"cmd_list\", \"title\": \"%s\", \"data\": %s}",
            lang_d ? lang_d->translate("label_commands", l) : "Commands", json_encode(cmds)));
    }
}

void logon() {
    string l = browser_lang ? browser_lang : "en";
    send_ui_init(l);

    string issue_path = "/etc/issue." + l;
    string issue = "";
    if (file_size(issue_path) > 0) {
        issue = read_file(issue_path);
    } else if (file_size("/etc/issue") > 0) {
        issue = read_file("/etc/issue");
    }
    if (issue && issue != "") write(issue + "\n");

    if (query_platform_account() != "") {
        platform_enter();
        return;
    }
    write(_t("prompt_id") + " ");
    input_to("input_account_id");
}

// 已通過平台認證：不詢問帳號密碼
void platform_enter() {
    current_id = claim_platform_character();
    if (current_id == "") {
        write("無法為此帳號建立角色。\n");
        destruct(this_object());
        return;
    }
    if (file_size("/data/user/" + current_id + ".o") > 0) {
        object user = load_user();
        if (user) enter_existing(user);
    } else {
        // 平台帳號的角色沒有世界密碼；建角前先認證 email
        current_pass = "";
        email_begin(query_platform_name());
    }
}

// email 認證通過後才建立角色
void email_verified(string email) {
    create_user(current_pass);
}

// 角色權限跟隨伺服器的管理者設定
void apply_platform_role(object user) {
    if (query_platform_account() == "") return;
    if (query_platform_admin()) {
        user->set_role("god");
    } else if (user->query_role() == "god") {
        user->set_role("player");
        user->set_write_paths(({}));
    }
}

// 不可命名為 get_id：別人對連線中的物件呼叫 get_id() 時會執行到這裡，並接走對方下一句輸入
void input_account_id(string input) {
    if (!input || input == "") {
        write(_t("prompt_id_empty") + " ");
        input_to("input_account_id");
        return;
    }
    current_id = lower_case(trim(input));
    if (!valid_account_id(current_id)) {
        write("帳號只能使用英文字母、數字、_ 與 -，最多 32 個字元。\n" + _t("prompt_id") + " ");
        input_to("input_account_id");
        return;
    }
    write(_t("prompt_pass") + " ");
    input_to("get_pass", 1);
}

object load_user() {
    object user = clone_object("/std/user.c");
    user->set_id(current_id);
    if (!user->do_restore()) {
        destruct(user);
        write("載入角色資料失敗。\n");
        destruct(this_object());
        return 0;
    }
    return user;
}

void push_ui(object user) {
    object ui = find_object("/daemon/ui_bridge_d.c");
    if (!ui) ui = load_object("/daemon/ui_bridge_d.c");
    if (ui) {
        ui->push_room_view(user);
        ui->push_char_view(user);
        ui->push_quest_list(user);
    }
}

void enter_existing(object user) {
    write("歡迎回來，" + current_id + "！\n");
    exec(user, this_object());
    user->set_lang(browser_lang ? browser_lang : "zh-TW");
    apply_platform_role(user);
    string start = user->query_last_location() ? user->query_last_location() : resolve_start_room();
    object room = load_object(start);
    if (!room) room = load_object(resolve_start_room());
    if (room) move_object(user, room);
    user->do_look();
    push_ui(user);
    destruct(this_object());
}

// password_hash 為空字串代表平台帳號的角色：沒有世界密碼，無法以世界登入進入
void create_user(string password_hash) {
    object user = clone_object("/std/user.c");
    user->set_id(current_id);
    user->set_password(password_hash);
    user->set_lang(browser_lang ? browser_lang : "zh-TW");
    user->set_role("player");
    // 有登記預設名稱的平台帳號（見 /secure/default_names_d.c）直接使用該名稱
    string default_name = load_object("/secure/default_names_d.c")->query_default_name(email_account);
    if (default_name) user->set_name(default_name, ({ current_id }));
    apply_platform_role(user);
    write("帳號建立完成！\n");
    exec(user, this_object());
    object room = load_object(resolve_start_room());
    if (room) move_object(user, room);
    user->do_look();
    user->do_save();
    if (verified_email) email_bind(verified_email, current_id);
    push_ui(user);
    destruct(this_object());
}

void get_pass(string input) {
    string save_path = "/data/user/" + current_id + ".o";

    if (file_size(save_path) > 0) {
        object user = load_user();
        if (!user) return;
        // crypt(明文, 雜湊) 相符時回傳該雜湊，否則回傳 0
        string saved = user->query_password();
        if (!stringp(saved) || saved == "" || crypt(input, saved) != saved) {
            destruct(user);
            write(_t("prompt_pass_wrong") + "\n");
            destruct(this_object());
            return;
        }
        enter_existing(user);
    } else {
        // bcrypt 每次雜湊結果不同，不可用兩次雜湊互相比對
        current_pass = crypt(input);
        write("建立新帳號：" + current_id + "\n請再次輸入密碼確認：");
        input_to("confirm_pass", 1);
    }
}

void confirm_pass(string input) {
    if (crypt(input, current_pass) != current_pass) {
        write("兩次輸入的密碼不一致。\n");
        destruct(this_object());
        return;
    }
    email_begin(current_id);
}
