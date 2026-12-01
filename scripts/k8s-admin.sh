#!/usr/bin/env bash
# 讓部署帶上管理者帳號 wade 的初始密碼（由 k8s-pr.sh 在改映像前呼叫）。
#
#   k8s-admin.sh <K8S_DIR> <manifest 相對路徑>
#
# 密碼來源（依序）：環境變數 MUD_ADMIN_PASSWORD，或檔案 $MUD_ADMIN_PASSWORD_FILE
# （預設 ~/.config/mud-hub/admin-password，單行）。密碼不會出現在命令列或輸出。
#
# 做兩件事，兩者都可重複執行：
#   1. tenants/wade/mud-admin-secret.yaml 不存在時，用 sops 加密建立 Secret mud-admin。
#      已存在時不重寫（sops 每次加密結果不同，重寫會讓每次部署都多出變更），
#      也就不會改變既有密碼。要換密碼請在伺服器上用 platformctl passwd。
#   2. 在 manifest 的 mud 容器加上環境變數 MUD_ADMIN_PASSWORD（取自該 Secret），
#      入口程式據此建立帳號。
# 沒有密碼且沒有既有的 Secret 時什麼都不做，部署照常進行，只是不會建立管理者。
set -euo pipefail

K8S_DIR="${1:?K8S_DIR}"
MANIFEST="${2:?manifest path}"
SECRET_REL="$(dirname "$MANIFEST")/mud-admin-secret.yaml"
PASSWORD_FILE="${MUD_ADMIN_PASSWORD_FILE:-$HOME/.config/mud-hub/admin-password}"

password="${MUD_ADMIN_PASSWORD:-}"
if [ -z "$password" ] && [ -f "$PASSWORD_FILE" ]; then
    IFS= read -r password < "$PASSWORD_FILE" || true
fi

if [ ! -f "$K8S_DIR/$SECRET_REL" ]; then
    if [ -z "$password" ]; then
        echo "ℹ️  沒有管理者密碼（MUD_ADMIN_PASSWORD 或 $PASSWORD_FILE），不建立管理者 Secret"
        exit 0
    fi
    if [ "${#password}" -lt 10 ] || [ "${#password}" -gt 72 ]; then
        echo "❌ 管理者密碼長度須為 10 到 72 位元組" >&2
        exit 1
    fi
    command -v sops >/dev/null || { echo "❌ 找不到 sops，無法加密管理者 Secret" >&2; exit 1; }
    case "$password" in *[\"\\$'\n']*) echo "❌ 管理者密碼不可含引號、反斜線、\$ 或換行" >&2; exit 1 ;; esac
    echo "🔐 建立 $SECRET_REL（sops 加密）"
    (
        cd "$K8S_DIR"
        printf 'apiVersion: v1\nkind: Secret\nmetadata:\n  name: mud-admin\n  namespace: mud\ntype: Opaque\nstringData:\n  MUD_ADMIN_PASSWORD: "%s"\n' "$password" |
            sops --encrypt --input-type yaml --output-type yaml --filename-override "$SECRET_REL" /dev/stdin > "$SECRET_REL.tmp"
        mv "$SECRET_REL.tmp" "$SECRET_REL"
    )
    grep -q 'ENC\[' "$K8S_DIR/$SECRET_REL" || { rm -f "$K8S_DIR/$SECRET_REL"; echo "❌ 加密失敗，已移除 $SECRET_REL" >&2; exit 1; }
fi

python3 - "$K8S_DIR/$MANIFEST" <<'PY'
import sys
from pathlib import Path

path = Path(sys.argv[1])
text = path.read_text(encoding="utf-8")
if "MUD_ADMIN_PASSWORD" in text:
    print("ℹ️  manifest 已有 MUD_ADMIN_PASSWORD")
    sys.exit(0)
anchor = "          ports:\n"
if text.count(anchor) != 1:
    print(f"❌ manifest 中找不到唯一的 mud 容器 ports 區塊: {path}", file=sys.stderr)
    sys.exit(1)
env = (
    "          env:\n"
    "            - name: MUD_ADMIN_PASSWORD\n"
    "              valueFrom:\n"
    "                secretKeyRef:\n"
    "                  name: mud-admin\n"
    "                  key: MUD_ADMIN_PASSWORD\n"
)
path.write_text(text.replace(anchor, env + anchor), encoding="utf-8")
print("📝 manifest 已加入 MUD_ADMIN_PASSWORD（取自 Secret mud-admin）")
PY
