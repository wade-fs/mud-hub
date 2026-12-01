// /cmds/cmd_practice.c - 自行修練已學會的技能
// 世界不覆寫本指令。技能系統 /secure/skill_d.c 提供：
//   mapping query_all_skills()               技能清單（必要）
//   string query_skill_name(string sid)      顯示名稱（必要）
//   string resolve_skill_id(string input)    別名轉技能 ID（選用）
//   int practice_skill(object me, string sid) 扣除消耗並加熟練度，資源不足時自己說明並回傳 0（必要）
inherit "/std/object";

#include "/include/ansi.h"

int main(object me, string verb, string arg) {
    if (!arg || arg == "") {
        write(select_lang(([ "en": "What do you want to practice? Usage: practice <skill_id>\n", "zh-TW": "你要練習什麼？用法：practice <技能ID>\n", "zh-CN": "你要练习什么？用法：practice <技能ID>\n" ])));
        return 1;
    }

    string sid = trim(arg);
    object skill_d = load_object("/secure/skill_d.c");
    if (function_exists("resolve_skill_id", skill_d)) sid = skill_d->resolve_skill_id(sid);

    if (!skill_d->query_all_skills()[sid]) {
        write(select_lang(([ "en": "No such skill.\n", "zh-TW": "沒有這種技能。\n", "zh-CN": "没有这种技能。\n" ])));
        return 1;
    }

    if (me->query_skill(sid) <= 0) {
        write(select_lang(([ "en": "You haven't even grasped the basics of this skill. Find someone to learn from first.\n", "zh-TW": "你連這門功夫的門檻都還沒摸到，先找人領悟（學習）一下吧。\n", "zh-CN": "你连这门功夫的门槛都还没摸到，先找人领悟（学习）一下吧。\n" ])));
        return 1;
    }

    if (!skill_d->practice_skill(me, sid)) return 1;

    write(select_lang(([ "en": "You practice '", "zh-TW": "你勤加練習『", "zh-CN": "你勤加练习『" ])) + skill_d->query_skill_name(sid) + select_lang(([ "en": "' diligently and feel more proficient.\n", "zh-TW": "』，感覺熟練了一些。\n", "zh-CN": "』，感觉熟练了一些。\n" ])));
    say(me->query_name() + select_lang(([ "en": " is practicing alone here.\n", "zh-TW": " 正專心地在那裡獨自比劃修練。\n", "zh-CN": " 正专心地在那里独自比划修练。\n" ])));

    me->save();
    return 1;
}

string help() {
    return select_lang(([
        "en": "【Command】\n  practice <skill>    Spend your own strength to practice a learned skill.\n",
        "zh-TW": "【指令】\n  practice <技能>    消耗自身的體力與精神，自行修練已學會的技能（消耗由各世界決定）。\n",
        "zh-CN": "【指令】\n  practice <技能>    消耗自身的体力与精神，自行修练已学会的技能（消耗由各世界决定）。\n"
    ]));
}

string *query_verbs() {
    return ({ "practice" });
}

string query_category() {
    return select_lang(([ "en": "Combat", "zh-TW": "戰鬥", "zh-CN": "战斗" ]));
}

// 需要世界的技能系統提供 practice_skill()
int query_available() {
    object skill_d = file_size("/secure/skill_d.c") > 0 ? load_object("/secure/skill_d.c") : 0;
    return skill_d && function_exists("practice_skill", skill_d) ? 1 : 0;
}
