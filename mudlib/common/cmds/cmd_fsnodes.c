// cmds/cmd_fsnodes.c - 查詢跨服通訊中的其他伺服器

inherit "/std/object.c";

string *query_verbs()   { return ({ "fsnodes" }); }
string query_category() { return "Communication"; }

// 名稱由對方伺服器自行宣告。驅動已移除控制字元與網頁標記，
// 這裡另外讓顏色標記失效，避免偽裝成系統訊息。
string remote_text(string s) {
    return replace_string(s, "$", "＄");
}

int main(object me, string verb, string arg) {
    mixed *nodes = federation_nodes();
    if (!sizeof(nodes)) {
        write("目前沒有可顯示的跨服節點。\n");
        return 1;
    }
    write("跨服節點（名稱與世界名稱由對方自行宣告，只有 # 後的節點 ID 經過認證）：\n");
    foreach (mapping node in nodes) {
        write("  " + remote_text(node["name"]) + " #" + substr(node["node_id"], 0, 8) + "\n");
        foreach (mapping w in node["worlds"]) {
            write("    - " + w["world_id"] + "「" + remote_text(w["name"]) + "」線上 " + w["online"] + " 人\n");
        }
    }
    return 1;
}

string help() {
    return "  fsnodes      列出跨服通訊中的其他伺服器、世界與線上人數\n";
}
