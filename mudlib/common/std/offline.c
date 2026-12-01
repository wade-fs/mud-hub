// /std/offline.c
// 角色離線時從世界上移除。角色檔繼承這個檔案，在 net_dead() 存檔之後呼叫。
// 每次登入都會建立新的角色物件並讀存檔；留下舊的會變成同一個 ID 的分身，
// 別的玩家給它的東西不會寫進任何存檔。

void remove_offline_body() {
    object me = this_object();

    object leader = me->query_leader();
    if (leader && leader != me) leader->remove_follower(me);
    object *followers = me->query_followers();
    if (followers) {
        foreach (object f in followers) {
            if (f && f != me && f->query_leader() == me) f->set_leader(0);
        }
    }

    // 寵物與身上物品不隨銷毀自動清掉；重新登入時依存檔另外建立（寵物不寫進存檔）
    object pet = me->query_pet();
    if (pet) destruct(pet);
    foreach (object item in all_inventory(me)) destruct(item);

    destruct(me);
}
