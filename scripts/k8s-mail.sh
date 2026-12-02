#!/usr/bin/env bash
# 讓部署帶上寄認證信的設定（由 k8s-pr.sh 在改映像前呼叫）。
#
#   k8s-mail.sh <K8S_DIR> <manifest 相對路徑>
#
# 設定來源：$MUD_MAIL_ENV_FILE（預設為本儲存庫根目錄的 .env，KEY=VALUE 格式），
# 取其中的 SMTP_HOST、SMTP_PORT、SMTP_USER、SMTP_PASS、SMTP_SECURE、SUPER_ADMIN_EMAIL，
# 以及選用的 MAIL_FROM、MAIL_FROM_NAME。密碼不會出現在命令列或輸出。
#
# 做兩件事，兩者都可重複執行：
#   1. tenants/wade/mud-mail-secret.yaml 不存在時，用 sops 加密建立 Secret mud-mail。
#      已存在時不重寫（sops 每次加密結果不同，重寫會讓每次部署都多出變更）。
#      要換設定請設 MUD_MAIL_FORCE=1 重新產生。
#   2. 在 manifest 的 mud 容器加上 envFrom（取自該 Secret）。
# 沒有設定檔且沒有既有的 Secret 時什麼都不做：伺服器會因為無法寄信而不能建立新角色。
set -euo pipefail

K8S_DIR="${1:?K8S_DIR}"
MANIFEST="${2:?manifest path}"
SECRET_REL="$(dirname "$MANIFEST")/mud-mail-secret.yaml"
ENV_FILE="${MUD_MAIL_ENV_FILE:-$(cd "$(dirname "$0")/.." && pwd)/.env}"

if [ ! -f "$K8S_DIR/$SECRET_REL" ] || [ -n "${MUD_MAIL_FORCE:-}" ]; then
    if [ ! -f "$ENV_FILE" ]; then
        echo "⚠️  找不到寄信設定 $ENV_FILE，不建立 mud-mail Secret：部署後新角色將無法建立（沒有認證信）" >&2
        exit 0
    fi
    command -v sops >/dev/null || { echo "❌ 找不到 sops，無法加密 mud-mail Secret" >&2; exit 1; }
    echo "🔐 建立 $SECRET_REL（sops 加密）"
    plain="$(python3 - "$ENV_FILE" <<'PY'
import json
import sys

want = ["SMTP_HOST", "SMTP_PORT", "SMTP_USER", "SMTP_PASS", "SMTP_SECURE",
        "SUPER_ADMIN_EMAIL", "MAIL_FROM", "MAIL_FROM_NAME"]
vals = {}
for line in open(sys.argv[1], encoding="utf-8"):
    line = line.strip()
    if not line or line.startswith("#") or "=" not in line:
        continue
    k, v = line.split("=", 1)
    k, v = k.strip(), v.strip()
    if len(v) >= 2 and v[0] == v[-1] and v[0] in "\"'":
        v = v[1:-1]
    if k in want:
        vals[k] = v
missing = [k for k in ("SMTP_HOST", "SMTP_USER", "SMTP_PASS", "SUPER_ADMIN_EMAIL") if not vals.get(k)]
if missing:
    print("缺少設定: " + ", ".join(missing), file=sys.stderr)
    sys.exit(1)
print("apiVersion: v1\nkind: Secret\nmetadata:\n  name: mud-mail\n  namespace: mud\ntype: Opaque\nstringData:")
for k in want:
    if k in vals:
        print(f"  {k}: {json.dumps(vals[k], ensure_ascii=False)}")
PY
)"
    (
        cd "$K8S_DIR"
        printf '%s\n' "$plain" |
            sops --encrypt --input-type yaml --output-type yaml --filename-override "$SECRET_REL" /dev/stdin > "$SECRET_REL.tmp"
        mv "$SECRET_REL.tmp" "$SECRET_REL"
    )
    unset plain
    grep -q 'ENC\[' "$K8S_DIR/$SECRET_REL" || { rm -f "$K8S_DIR/$SECRET_REL"; echo "❌ 加密失敗，已移除 $SECRET_REL" >&2; exit 1; }
    # 值必須都已加密（SMTP_PASS 以 ENC[ 開頭）
    grep -qE '^[[:space:]]+SMTP_PASS: ENC\[' "$K8S_DIR/$SECRET_REL" || { rm -f "$K8S_DIR/$SECRET_REL"; echo "❌ Secret 內容沒有加密，已移除" >&2; exit 1; }
fi

[ -f "$K8S_DIR/$SECRET_REL" ] || exit 0

python3 - "$K8S_DIR/$MANIFEST" <<'PY'
import sys
from pathlib import Path

path = Path(sys.argv[1])
text = path.read_text(encoding="utf-8")
if "mud-mail" in text:
    print("ℹ️  manifest 已有 mud-mail")
    sys.exit(0)
anchor = "          ports:\n"
if text.count(anchor) != 1:
    print(f"❌ manifest 中找不到唯一的 mud 容器 ports 區塊: {path}", file=sys.stderr)
    sys.exit(1)
env = (
    "          envFrom:\n"
    "            - secretRef:\n"
    "                name: mud-mail\n"
)
path.write_text(text.replace(anchor, env + anchor), encoding="utf-8")
print("📝 manifest 已加入 envFrom mud-mail（SMTP 與管理者信箱設定）")
PY
