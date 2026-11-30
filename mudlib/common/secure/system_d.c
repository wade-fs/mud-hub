// /secure/system_d.c
// 世界識別與核心設定守護進程
//
// 兩種身分必須分開：
//   MudLib 身分  query_mudlib_id()   取自 manifest.json，代表「這是哪一套 MudLib」，不可在遊戲內修改。
//   伺服器身分   query_server_id()   代表「這一台部署」在跨服網路上的名稱，可由管理者改名，
//                                    保存在 /data/system.o。未改名時沿用 MudLib 身分。

inherit "/std/object.c";

string server_name;
string server_id;

// 舊版 system.o 的欄位，僅供一次性遷移（當時兩種身分共用同一組欄位）
string mudlib_name;
string mudlib_id;

string query_mudlib_id() {
    mapping mf = query_world_manifest();
    if (mf["mudlib_id"]) return mf["mudlib_id"];
    if (mf["world_id"]) return mf["world_id"];
    return "mudhub.world";
}

string query_mudlib_name() {
    mapping mf = query_world_manifest();
    return mf["name"] ? mf["name"] : "MudHub World";
}

void create() {
    ::create();
    restore_object("/data/system.o");
    if (!server_id || server_id == "") {
        // 舊存檔記錄的就是這台伺服器的跨服身分（可能已被改名），必須沿用
        server_id   = (mudlib_id && mudlib_id != "") ? mudlib_id : query_mudlib_id();
        server_name = (mudlib_name && mudlib_name != "") ? mudlib_name : query_mudlib_name();
        mudlib_id   = "";
        mudlib_name = "";
        save_object("/data/system.o");
    }
    // 源流福爾摩沙改名前自動存下的預設身分改用新名稱；管理者自訂過的名稱不動
    if (server_id == "fantasy.space" && server_name == "Fantasy Space" &&
        query_mudlib_id() == "formosa.saga") {
        server_id   = query_mudlib_id();
        server_name = query_mudlib_name();
        save_object("/data/system.o");
    }
}

string query_server_id()   { return server_id; }
string query_server_name() { return server_name; }

void set_server_identity(string name, string id) {
    server_name = name;
    server_id   = id;
    save_object("/data/system.o");
}
