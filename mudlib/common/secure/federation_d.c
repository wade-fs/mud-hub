// /secure/federation_d.c
// 跨服聊天顯示。由 Driver 以固定路徑呼叫。
//
// 參數來自其他伺服器（開放加入，任何人都能傳送），Driver 已清理控制字元與標記。
// 這裡只能把它們當文字顯示：不得解析指令、載入物件或呼叫函式。
// 訊息必須以固定文字開頭。

#include "/include/ansi.h"

inherit "/std/object";

// node_id 為空代表本機訊息。server_name 由對方自行宣告，只有 node_id 經過認證，
// 因此顯示時附上 node_id 的前幾碼以便分辨同名伺服器。
void receive_federation_chat(string node_id, string server_name, string world_id, string sender, string text) {
    string origin = server_name;
    object *list = users();
    string line;
    int i;

    if (node_id != "") origin += "#" + substr(node_id, 0, 8);
    if (world_id != "") origin += "/" + world_id;
    line = "$HIM$【跨服】$NOR$" + sender + "@" + origin + "：" + text + "\n";

    for (i = 0; i < sizeof(list); i++) {
        if (list[i]) tell_object(list[i], line);
    }
}
