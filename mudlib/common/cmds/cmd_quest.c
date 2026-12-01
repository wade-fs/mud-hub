// cmds/cmd_quest.c - 任務指令（查看、接取、選擇分支）
// 世界不覆寫本指令。資料來源：
//   /daemon/quest_engine_d.c（common 有預設版本，世界可覆蓋）
//     string query_all_status_report(object who)  整份任務報告；有的話先顯示
//     int manages_quest(string qid)               報告已涵蓋的任務，清單不重複列出（預設為 query_quest(qid) 有定義）
//     mapping query_quest(string qid)             任務定義（name、desc）
//     accept_quest / choose_branch                有 accept_quest 才開放 accept、choose、info 子指令
//   /secure/quest_d.c: mapping query_quest_info(string qid)  舊式任務資訊（name、desc、goal）
//   角色：query_quests()、query_quest(qid)

#include "/include/ansi.h"

string *query_verbs()   { return ({ "quest", "quests", "task", "tasks" }); }
string query_category() { return select_lang(([ "en": "General", "zh-TW": "一般", "zh-CN": "一般" ])); }

string status_label(string status) {
    if (status == "active")
        return "$HIG$" + select_lang(([ "en": "[Active]", "zh-TW": "[進行中]", "zh-CN": "[进行中]" ])) + "$NOR$";
    if (status == "completed" || status == "done")
        return "$HIY$" + select_lang(([ "en": "[Completed]", "zh-TW": "[已完成]", "zh-CN": "[已完成]" ])) + "$NOR$";
    return "[" + (stringp(status) ? status : "unknown") + "]";
}

int is_covered(object qed, string qid) {
    if (!qed) return 0;
    if (function_exists("manages_quest", qed)) return qed->manages_quest(qid);
    return mapp(qed->query_quest(qid)) ? 1 : 0;
}

int list_quests(object me, object qed) {
    int reported = 0;
    if (qed && function_exists("query_all_status_report", qed)) {
        write(qed->query_all_status_report(me) + "\n");
        reported = 1;
    }

    mapping quests = me->query_quests();
    object quest_d = file_size("/secure/quest_d.c") > 0 ? load_object("/secure/quest_d.c") : 0;
    string out = "";
    if (mapp(quests) && sizeof(quests) > 0) {
        foreach (string qid in keys(quests)) {
            mapping qdata = quests[qid];
            if (!mapp(qdata)) continue;
            if (reported && is_covered(qed, qid)) continue;

            mapping info = quest_d ? quest_d->query_quest_info(qid) : 0;
            mapping qdef = (!info && qed) ? qed->query_quest(qid) : 0;
            string status = qdata["status"];
            if (mapp(info)) {
                out += status_label(status) + " " + info["name"] + "\n";
                out += select_lang(([ "en": "  Desc: ", "zh-TW": "  描述：", "zh-CN": "  描述：" ])) + info["desc"] + "\n";
                if (status == "active" && mapp(info["goal"]) && mapp(qdata["progress"]))
                    out += sprintf(select_lang(([ "en": "  Progress: %d / %d\n", "zh-TW": "  進度：%d / %d\n", "zh-CN": "  进度：%d / %d\n" ])), qdata["progress"]["count"], info["goal"]["count"]);
            } else if (mapp(qdef)) {
                out += status_label(status) + " " + (qdef["name"] ? qdef["name"] : qid) + " (" + qid + ")\n";
            }
        }
    }

    if (out != "") {
        string title = reported
            ? select_lang(([ "en": "\n=== Other Quests ===\n", "zh-TW": "\n=== 其他附屬歷練 ===\n", "zh-CN": "\n=== 其他附属历练 ===\n" ]))
            : select_lang(([ "en": "\n=== My Quest List ===\n", "zh-TW": "\n=== 我的任務清單 ===\n", "zh-CN": "\n=== 我的任务清单 ===\n" ]));
        write("$HIW$" + title + "$NOR$" + out + "$HIW$====================\n\n$NOR$");
    } else if (!reported) {
        write(select_lang(([ "en": "You have no active quests.\n", "zh-TW": "你目前沒有任何任務紀錄。\n", "zh-CN": "你目前没有任何任务纪录。\n" ])));
    }
    return 1;
}

int main(object me, string verb, string arg) {
    object qed = file_size("/daemon/quest_engine_d.c") > 0 ? load_object("/daemon/quest_engine_d.c") : 0;

    // 子指令只在任務引擎支援接取時開放；沒有的引擎一律顯示清單
    if (qed && function_exists("accept_quest", qed) && arg && arg != "") {
        mixed *parts = explode(trim(arg), " ");
        string sub = sizeof(parts) > 0 ? parts[0] : "";
        string qid = sizeof(parts) > 1 ? parts[1] : "";
        string choice_id = sizeof(parts) > 2 ? parts[2] : "";

        if (sub == "accept" && qid != "") {
            qed->accept_quest(me, qid);
            return 1;
        }
        if (sub == "choose" && qid != "" && choice_id != "") {
            qed->choose_branch(me, qid, choice_id);
            return 1;
        }
        if (sub == "info" && qid != "") {
            mapping qdef = qed->query_quest(qid);
            if (!qdef) {
                write(select_lang(([ "en": "Quest not found: ", "zh-TW": "找不到任務：", "zh-CN": "找不到任务：" ])) + qid + "\n");
                return 1;
            }
            write("{HIW}" + (qdef["name"] ? qdef["name"] : qid) + "{NOR}\n");
            if (qdef["desc"]) write(qdef["desc"] + "\n");
            mixed pq = me->query_quest(qid);
            if (mapp(pq)) {
                write(select_lang(([ "en": "Status: ", "zh-TW": "狀態：", "zh-CN": "状态：" ])) + (pq["status"] ? pq["status"] : "unknown") + "\n");
                write(select_lang(([ "en": "Stage: ", "zh-TW": "進度：階段 ", "zh-CN": "进度：阶段 " ])) + (pq["stage"] ? pq["stage"] : 0) + "\n");
            }
            return 1;
        }
        if (sub != "list") {
            write(select_lang(([
                "en": "Usage: quest [list|accept <id>|choose <id> <choice>|info <id>]\n",
                "zh-TW": "用法：quest [list|accept <id>|choose <id> <choice>|info <id>]\n",
                "zh-CN": "用法：quest [list|accept <id>|choose <id> <choice>|info <id>]\n"
            ])));
            return 1;
        }
    }

    return list_quests(me, qed);
}

string help() {
    return select_lang(([
        "en": "【Command】\n  quest    View current quest progress and completion records.\n  quest accept <id> | choose <id> <choice> | info <id>    (where the world supports it)\n",
        "zh-TW": "【指令】\n  quest    查看當前任務進度與完成紀錄\n  quest accept <id> | choose <id> <選項> | info <id>    （世界支援時）\n",
        "zh-CN": "【指令】\n  quest    查看当前任务进度与完成纪录\n  quest accept <id> | choose <id> <选项> | info <id>    （世界支持时）\n"
    ]));
}
