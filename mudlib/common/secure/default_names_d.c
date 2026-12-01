// /secure/default_names_d.c - 平台帳號的預設角色名稱
//
// 平台帳號第一次進入世界建角時，如果帳號在這裡有登記名稱，就直接使用，
// 不再詢問暱稱。只決定名字：管理者身分仍由伺服器的 -admins 決定。

mapping names = ([
    "wade": "菠蘿麵包",
]);

// 回傳帳號的預設角色名稱；沒有登記時回傳 0
string query_default_name(string account) {
    if (!stringp(account) || account == "") return 0;
    return names[account];
}
