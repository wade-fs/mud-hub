// daemon/ui_bridge_d.c - UI Bridge 守護進程 (Phase 2 MVVM)
// 將房間/任務/角色狀態打包為結構化 ViewModel DTO（供 Web + ANSI 使用）

#include "/include/config.h"
#include "/include/mvvm_protocol.h"

inherit "/std/object.c";

void create() {
    ::create();
}

// ── 房間 ViewModel ─────────────────────────────────────────
mapping build_room_view(object room, object viewer) {
    if (!room) return ([]);

    mapping view = ([
        "type":         "room",
        "path":         base_name(room),
        "short":        to_string(room->query_short()),
        "long":         to_string(room->query_long()),
        "exits":        ([ ]),
        "npcs":         ({ }),
        "items":        ({ }),
        "inspectables": ({ }),
        "actions":      ({ }),
        "sensory":      ([ ]),
        "flags":        function_exists("query_flags", room) ? room->query_flags() : ([])
    ]);

    object rf = find_object(ROOM_FACTORY_D);
    mapping exits = room->query_exits();
    if (mapp(exits)) {
        string *dirs = keys(exits);
        for (int i = 0; i < sizeof(dirs); i++) {
            string d = dirs[i];
            string dest = exits[d];
            string dest_short = "";
            object dest_ob = find_object(dest);
            if (dest_ob) {
                dest_short = to_string(dest_ob->query_short());
            } else if (rf) {
                mapping rdata = rf->query_room_data(dest);
                if (mapp(rdata) && rdata["short"]) dest_short = to_string(select_lang(rdata["short"]));
            }
            view["exits"][d] = ([
                "direction": d,
                "dest":      dest,
                "short":     dest_short
            ]);
        }
    }

    // 有些世界以 exclude_cmds 排除共用的 talk 指令
    object command_d = find_object("/secure/command_d.c");
    mapping cmd_map = command_d ? command_d->query_cmd_map() : ([]);
    int has_talk = mapp(cmd_map) && cmd_map["talk"] ? 1 : 0;

    object *inv = all_inventory(room);
    for (int i = 0; i < sizeof(inv); i++) {
        object ob = inv[i];
        if (ob == viewer) continue;
        mixed ids = ob->query_id();
        string key_id = (arrayp(ids) && sizeof(ids) > 0) ? to_string(ids[0]) : base_name(ob);
        mapping ob_view = ([
            "short": to_string(ob->query_short()),
            "id":    key_id,
            "path":  base_name(ob)
        ]);
        if (living(ob)) {
            if (function_exists("query_npc_state", ob)) {
                ob_view["state"] = ob->query_npc_state();
            }
            if (function_exists("query_dialogue", ob)) {
                // 前端依此決定送出 talk 或 look
                if (has_talk) ob_view["talkable"] = 1;
                mixed def_node = ob->query_dialogue("default");
                if (mapp(def_node) && arrayp(def_node["choices"])) {
                    ob_view["choices"] = def_node["choices"];
                }
            }
            view["npcs"] += ({ ob_view });
        } else {
            view["items"] += ({ ob_view });
        }
    }

    if (function_exists("query_item_ids", room)) {
        mapping item_ids = room->query_item_ids();
        if (mapp(item_ids) && sizeof(item_ids) > 0) {
            view["inspectables"] = keys(item_ids);
        }
    }

    if (function_exists("query_action_rules", room)) {
        mapping rules = room->query_action_rules();
        if (mapp(rules) && sizeof(rules) > 0) {
            string *verbs = keys(rules);
            for (int i = 0; i < sizeof(verbs); i++) {
                string v = verbs[i];
                mapping r = rules[v];
                if (!mapp(r)) continue;
                string lbl = r["label"] ? to_string(select_lang(r["label"])) : v;
                mixed targets = arrayp(r["targets"]) ? r["targets"] : ({});
                view["actions"] += ({ ([
                    "verb":    v,
                    "label":   lbl,
                    "targets": targets
                ]) });
            }
        }
    }

    if (function_exists("query_hidden_elements", room)) {
        mapping h = room->query_hidden_elements();
        if (mapp(h) && sizeof(h) > 0) view["sensory"]["search"] = keys(h);
    }
    if (function_exists("query_touch_descs", room)) {
        mapping t = room->query_touch_descs();
        if (mapp(t) && sizeof(t) > 0) view["sensory"]["touch"] = keys(t);
    }
    if (function_exists("query_smell_descs", room)) {
        mapping s = room->query_smell_descs();
        if (mapp(s) && sizeof(s) > 0) view["sensory"]["smell"] = keys(s);
    }
    if (function_exists("query_listen_descs", room)) {
        mapping l = room->query_listen_descs();
        if (mapp(l) && sizeof(l) > 0) view["sensory"]["listen"] = keys(l);
    }

    return view;
}

int read_stat(object who, string stat_key) {
    if (!who || !stat_key || stat_key == "") return 0;
    string fn = "query_stat_" + stat_key;
    if (function_exists(fn, who)) {
        return to_int(call_other(who, fn));
    }
    if (function_exists("query_stat", who)) {
        return to_int(who->query_stat(stat_key));
    }
    if (function_exists("query", who)) {
        return to_int(who->query(stat_key));
    }
    return 0;
}

// ── 角色狀態清單 ──────────────────────────────────────────
// info 指令與網頁角色面板都依這份清單顯示，不認識任何屬性的規則。每一項：
//   "key"    識別字
//   "label"  顯示名稱（由世界決定名稱與語言）
//   "value"  整數或字串（字串可含顏色標籤）
//   "max"    選填，大於 0 時畫量表
//   "note"   選填，附註（只出現在文字版）
//   "group"  選填，段落標題；相同標題的項目要相鄰
// 世界在角色上實作 query_status_entries(int detail) 即可自訂；沒有的項目就不要列。
// detail 為 1 表示玩家主動查看。查詢時會改變遊戲狀態或成本高的段落，只能在這時加入：
// 面板在背景頻繁以 0 呼叫。
private mapping entry(string key, mapping label, mixed value) {
    return ([ "key": key, "label": select_lang(label), "value": value ]);
}

private mapping bar(string key, mapping label, int value, int max) {
    mapping e = entry(key, label, value);
    e["max"] = max;
    return e;
}

// 沒有自訂清單的世界使用：只列角色實際擁有的資料
mixed *default_status_entries(object who) {
    object sd = find_object(SCHEMA_D);
    if (!sd) sd = load_object(SCHEMA_D);
    int level = who->query_level();
    string realm = sd ? sd->query_realm_for_level("", level) : ("Lv." + level);
    mixed *list = ({ realm == "Lv." + level
        ? entry("level", ([ "en": "Level", "zh-TW": "等級", "zh-CN": "等级" ]), level)
        : entry("realm", ([ "en": "Realm", "zh-TW": "境界", "zh-CN": "境界" ]), realm + " (Lv." + level + ")") });

    string race = function_exists("query_race", who) ? who->query_race() : 0;
    if (race && race != "") list += ({ entry("race", ([ "en": "Race", "zh-TW": "種族", "zh-CN": "种族" ]), race) });

    if (function_exists("query_max_hp", who) && who->query_max_hp() > 0)
        list += ({ bar("hp", ([ "en": "HP", "zh-TW": "氣血", "zh-CN": "气血" ]), who->query_hp(), who->query_max_hp()) });
    if (function_exists("query_max_mp", who) && who->query_max_mp() > 0)
        list += ({ bar("mp", ([ "en": "MP", "zh-TW": "神識", "zh-CN": "神识" ]), who->query_mp(), who->query_max_mp()) });
    if (function_exists("query_max_sp", who) && who->query_max_sp() > 0)
        list += ({ bar("sp", ([ "en": "Stamina", "zh-TW": "精力", "zh-CN": "精力" ]), who->query_sp(), who->query_max_sp()) });

    if (function_exists("query_attack", who))
        list += ({ entry("atk", ([ "en": "Attack", "zh-TW": "攻擊", "zh-CN": "攻击" ]), who->query_attack()) });
    if (function_exists("query_defence", who))
        list += ({ entry("def", ([ "en": "Defence", "zh-TW": "防禦", "zh-CN": "防御" ]), who->query_defence()) });
    if (function_exists("query_money", who)) {
        string money = sd ? sd->format_money(who->query_money()) : to_string(who->query_money());
        list += ({ entry("money", ([ "en": "Money", "zh-TW": "財富", "zh-CN": "财富" ]), money) });
    }

    // 屬性：世界 schema 有名稱、而且角色有值的才列
    mapping labels = sd ? sd->query_stat_labels("") : ([]);
    string *keys_in_order = ({ "str", "con", "int", "spi", "dex", "per", "wis", "cha" });
    foreach (string k in keys_in_order) {
        int v = labels[k] ? read_stat(who, k) : 0;
        if (v != 0) list += ({ ([ "key": k, "label": labels[k], "value": v ]) });
    }
    return list;
}

mixed *build_status_entries(object who, int detail) {
    if (!who) return ({});
    if (function_exists("query_status_entries", who)) return who->query_status_entries(detail);
    return default_status_entries(who);
}

// ── 角色 ViewModel ─────────────────────────────────────────
mapping build_char_view(object who) {
    if (!who) return ([]);

    object sd = find_object(SCHEMA_D);
    if (!sd) sd = load_object(SCHEMA_D);

    int lv = who->query_level();
    int money_raw = who->query_money();
    string money_fmt = sd ? sd->format_money(money_raw) : (money_raw + " 元");
    string realm = sd ? sd->query_realm_for_level("", lv) : ("Lv." + lv);
    mapping labels = sd ? sd->query_stat_labels("") : ([]);

    int sp_val = function_exists("query_sp", who) ? who->query_sp() : 0;
    int max_sp_val = function_exists("query_max_sp", who) ? who->query_max_sp() : 0;
    string guild_val = function_exists("query_guild", who) ? to_string(who->query_guild()) : "";

    return ([
        "type":        "character",
        "id":          to_string(function_exists("query_id", who) ? who->query_id() : who->get_id()),
        "name":        to_string(who->query_short()),
        "level":       lv,
        "realm":       realm,
        "hp":          who->query_hp(),
        "max_hp":      who->query_max_hp(),
        "mp":          who->query_mp(),
        "max_mp":      who->query_max_mp(),
        "sp":          sp_val,
        "max_sp":      max_sp_val,
        "atk":         who->query_attack(),
        "def":         who->query_defence(),
        "str":         read_stat(who, "str"),
        "con":         read_stat(who, "con"),
        "int":         read_stat(who, "int"),
        "spi":         read_stat(who, "spi"),
        "dex":         read_stat(who, "dex"),
        "per":         read_stat(who, "per"),
        "wis":         read_stat(who, "wis"),
        "cha":         read_stat(who, "cha"),
        "stat_labels": labels,
        "money":       money_fmt,
        "money_raw":   money_raw,
        // 網頁依 entries 畫角色面板；display_name、title 是面板標題
        "entries":     build_status_entries(who, 0),
        "display_name": to_string(function_exists("query_name", who) ? who->query_name() : who->query_short()),
        "title":       realm,
        "guild":       guild_val,
        "race":        to_string(who->query_race())
    ]);
}

// ── 任務清單 ViewModel ────────────────────────────────────
mapping build_quest_list(object who) {
    if (!who) return ([ "type": "quest_list", "quests": ({}) ]);
    mapping quests = who->query_quests();
    if (!mapp(quests)) return ([ "type": "quest_list", "quests": ({}) ]);

    mapping view = ([ "type": "quest_list", "quests": ({}) ]);

    object qed = find_object(QUEST_ENGINE_D);
    string *qids = keys(quests);
    for (int i = 0; i < sizeof(qids); i++) {
        string qid = qids[i];
        mixed  pq  = quests[qid];
        if (!mapp(pq)) continue;

        mapping qdef = qed ? qed->query_quest(qid) : 0;
        string qname = (qdef && qdef["name"]) ? qdef["name"] : qid;
        string qdesc = (qdef && qdef["desc"]) ? qdef["desc"] : "";
        string status = pq["status"] ? pq["status"] : "unknown";
        int cur_stage = pq["stage"] ? pq["stage"] : 0;

        string stage_desc = "";
        mixed *choice_list = ({});
        if (status == "active" && mapp(qdef) && arrayp(qdef["stages"])) {
            mixed *stages = qdef["stages"];
            if (cur_stage >= 0 && cur_stage < sizeof(stages) && mapp(stages[cur_stage])) {
                mapping st = stages[cur_stage];
                if (st["desc"]) stage_desc = to_string(select_lang(st["desc"]));
                mixed st_choices = st["choices"];
                if (mapp(st_choices)) {
                    string *ckeys = keys(st_choices);
                    for (int j = 0; j < sizeof(ckeys); j++) {
                        string cid = ckeys[j];
                        mapping cdef = st_choices[cid];
                        if (!mapp(cdef)) continue;
                        if (stringp(cdef["require_flag"]) && !who->query_quest_flag(cdef["require_flag"])) continue;
                        string clbl = cdef["label"] ? to_string(select_lang(cdef["label"])) : cid;
                        choice_list += ({ ([ "id": cid, "label": clbl ]) });
                    }
                } else if (arrayp(st_choices)) {
                    for (int j = 0; j < sizeof(st_choices); j++) {
                        mapping cdef = st_choices[j];
                        if (!mapp(cdef) || !stringp(cdef["id"])) continue;
                        if (stringp(cdef["require_flag"]) && !who->query_quest_flag(cdef["require_flag"])) continue;
                        string clbl = cdef["label"] ? to_string(select_lang(cdef["label"])) : cdef["id"];
                        choice_list += ({ ([ "id": cdef["id"], "label": clbl ]) });
                    }
                }
            }
        }

        view["quests"] += ({ ([
            "id":         qid,
            "name":       qname,
            "desc":       qdesc,
            "status":     status,
            "stage":      cur_stage,
            "stage_desc": stage_desc,
            "choices":    choice_list
        ]) });
    }
    return view;
}

// ── 推送到玩家 ─────────────────────────────────────────────
// 指令面板的清單。管理類別只給管理者
void push_cmd_list(object who) {
    if (!who) return;
    object cmd_d = load_object("/secure/command_d");
    object lang_d = load_object("/secure/language_d.c");
    if (!cmd_d || !lang_d) return;
    string lang = who->query_lang();
    mapping cmds = cmd_d->query_categorized_commands(lang);
    if (who->query_role() != "god" && who->query_role() != "wizard") {
        m_delete(cmds, lang_d->translate("cat_admin", lang));
    }
    tell_object(who, sprintf("{\"ui\": \"cmd_list\", \"title\": \"%s\", \"data\": %s}",
        lang_d->translate("cmd_list", lang), json_encode(cmds)));
}

void push_room_view(object who) {
    if (!who) return;
    object room = environment(who);
    if (!room) return;
    mapping view = build_room_view(room, who);
    tell_object(who, sprintf("{\"ui\": \"%s\", \"data\": %s}", UI_ROOM_VIEW, json_encode(view)));
}

void push_char_view(object who) {
    if (!who) return;
    mapping view = build_char_view(who);
    tell_object(who, sprintf("{\"ui\": \"%s\", \"data\": %s}", UI_CHAR_VIEW, json_encode(view)));
}

void push_quest_list(object who) {
    if (!who) return;
    mapping view = build_quest_list(who);
    tell_object(who, sprintf("{\"ui\": \"%s\", \"data\": %s}", UI_QUEST_LIST, json_encode(view)));
}
