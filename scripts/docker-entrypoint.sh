#!/bin/sh
# 容器啟動：先建立管理者平台帳號（若尚未存在），再啟動 Gateway。
#
# MUD_ADMIN_NAME      管理者帳號名稱，預設 wade。永遠列入 -admins，因此不能被別人搶註冊。
# MUD_ADMIN_PASSWORD  管理者初始密碼（10 到 72 位元組），來自 Secret。
#                     沒有設定時不建立帳號；帳號已存在時不會覆寫密碼。
#                     之後要改密碼用：platformctl -accounts <帳號檔> passwd <帳號>
set -u

ADMIN="${MUD_ADMIN_NAME:-wade}"
DATA="${MUD_DATA_DIR:-/app/data}"
ACCOUNTS="$DATA/platform/accounts.json"

if [ -n "${MUD_ADMIN_PASSWORD:-}" ]; then
    if err=$(printf '%s\n' "$MUD_ADMIN_PASSWORD" | ./bin/platformctl -accounts "$ACCOUNTS" create "$ADMIN" 2>&1 >/dev/null); then
        echo "👤 已建立管理者帳號 $ADMIN"
    else
        case "$err" in
            *已被使用*) echo "👤 管理者帳號 $ADMIN 已存在，維持原密碼" ;;
            *) echo "⚠️  無法建立管理者帳號 $ADMIN：$err" >&2 ;;
        esac
    fi
else
    echo "ℹ️  未設定 MUD_ADMIN_PASSWORD，不建立管理者帳號 $ADMIN"
fi
unset MUD_ADMIN_PASSWORD

exec "$@" -admins "$ADMIN"
