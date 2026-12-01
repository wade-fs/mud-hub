// /cmds/cmd_suicide.c
// 自殺指令：suicide (徹底刪除角色並備份)

inherit "/std/object";

#include "/include/config.h"
#include "/include/ansi.h"

int main(object me, string verb, string arg) {
    // 角色檔沒有繼承 /std/retire.c 的世界無法使用
    if (!function_exists("retire_save", me)) {
        write(select_lang(([ "en": "This world does not support this command.\n", "zh-TW": "這個世界不支援這個指令。\n", "zh-CN": "这个世界不支持这个指令。\n" ])));
        return 1;
    }

    if (arg != "-f") {
        write("$HIR$" + select_lang(([ "en": "【EXTREME DANGER】 This command will completely delete your character data!\n", "zh-TW": "【極度危險】此指令將徹底刪除您的角色資料！\n", "zh-CN": "【极度危险】此指令将彻底删除您的角色资料！\n" ])) + "$NOR$");
        write(select_lang(([ "en": "Your items will be cleared, your save file will be moved to backup, and you must re-register to play again.\n", "zh-TW": "您的物品將被清空，存檔將被移至備份區，您必須重新註冊才能再次遊戲。\n", "zh-CN": "您的物品将被清空，存档将被移至备份区，您必须重新注册才能再次游戏。\n" ])));
        write(select_lang(([ "en": "If you are absolutely sure, enter: suicide -f\n", "zh-TW": "如果您確定要這麼做，請輸入：suicide -f\n", "zh-CN": "如果您确定要这么做，请输入：suicide -f\n" ])));
        return 1;
    }

    if (me->query_retired()) return 1;

    // 先存下最新狀態（含身上物品），再把存檔移到備份區。
    // 任何一步失敗就中止，角色與物品都不能受影響
    me->save();
    string backup = me->retire_save();
    if (backup == "") {
        write("$RED$" + select_lang(([ "en": "Backup failed, so nothing was deleted. Your character and items are unchanged.\n", "zh-TW": "備份失敗，已中止。您的角色與物品沒有任何變動。\n", "zh-CN": "备份失败，已中止。您的角色与物品没有任何变动。\n" ])) + "$NOR$");
        return 1;
    }

    write("$RED$" + select_lang(([ "en": "\nYou feel your life force draining rapidly... This is a true end.\n", "zh-TW": "\n你感覺到生命力正在飛速流逝... 這是一場真正的終結。\n", "zh-CN": "\n你感觉到生命力正在飞速流逝... 这是一场真正的终结。\n" ])) + "$NOR$");
    write("$GRN$" + select_lang(([ "en": "Your character data has been moved to backup.\n", "zh-TW": "角色資料已移至備份區。\n", "zh-CN": "角色资料已移至备份区。\n" ])) + "$NOR$");

    object *inv = all_inventory(me);
    for (int i = 0; i < sizeof(inv); i++) {
        destruct(inv[i]);
    }

    write("$HIR$" + select_lang(([ "en": "Goodbye, ", "zh-TW": "再見了，", "zh-CN": "再见了，" ])) + me->query_name() + select_lang(([ "en": ". Hope to see you in another incarnation.\n", "zh-TW": "。希望在另一個輪迴還能見到你。\n", "zh-CN": "。希望在另一个轮回还能见到你。\n" ])) + "$NOR$");
    write("$CYN$" + select_lang(([ "en": "\n(System will automatically return to login screen in 3 seconds...)\n", "zh-TW": "\n(系統將在 3 秒後自動返回登入介面...)\n", "zh-CN": "\n(系统将在 3 秒后自动返回登入介面...)\n" ])) + "$NOR$");
    return 1;
}

string help() {
    return select_lang(([
        "en": "【Suicide Command】\n  suicide -f     Completely delete current character (data backed up then removed)\n\n  Warning: This is not a normal death, you will lose your entire character save!\n",
        "zh-TW": "【自殺指令】\n  suicide -f     徹底刪除當前角色（資料將備份後移除）\n\n  警告：這不是一 般的死亡，這會讓您失去整個角色存檔！\n",
        "zh-CN": "【自杀指令】\n  suicide -f     彻底删除当前角色（资料将备份后移除）\n\n  警告：这不是一 般的死亡，这会让您失去整个角色存档！\n"
        ]));
}

string *query_verbs() {
    return ({ "suicide" });
}

string query_category() {
    return select_lang(([ "en": "Special", "zh-TW": "特殊", "zh-CN": "特殊" ]));
}

