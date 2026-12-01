#!/usr/bin/env bash
# 檢查 mudlib/worlds/ 下的世界：靜態工具、LPC 測試、世界自帶的 tests/check.sh。
# 用法：scripts/test-worlds.sh [世界目錄名...]，未指定時檢查全部。需先 make mudhub。
# LPC 測試一律使用空的資料目錄，位置與正式環境一致：<資料根目錄>/<world_id>/。
set -uo pipefail
cd "$(dirname "$0")/.."

TEST_PORT="${TEST_PORT:-28765}"
TIMEOUT="${WORLD_TEST_TIMEOUT:-600}"
export PYTHONDONTWRITEBYTECODE=1

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

worlds=("$@")
if [ ${#worlds[@]} -eq 0 ]; then
    for manifest in mudlib/worlds/*/manifest.json; do
        worlds+=("$(basename "$(dirname "$manifest")")")
    done
fi

failed=()

# step <名稱> <指令...>：失敗時印出輸出的相關部分
step() {
    local name=$1
    shift
    if "$@" >"$tmp/step.log" 2>&1; then
        echo "  ✅ $name"
        return 0
    fi
    echo "  ❌ $name"
    grep -E 'FAIL|ERROR|❌|失敗' "$tmp/step.log" | head -20
    tail -5 "$tmp/step.log"
    failed+=("$id: $name")
    return 1
}

# lpc_tests <世界目錄>：資料目錄依該目錄 manifest 的 world_id 命名
lpc_tests() {
    local world_id
    world_id=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1], encoding="utf-8"))["world_id"])' "$1/manifest.json") || return 1
    MUD_TEST_MODE=1 timeout "$TIMEOUT" ./bin/mudhub -platform-auth=false \
        -common mudlib/common -mudlib "$1" -data "$tmp/data/$world_id" \
        -master master.c --hub none --port "$TEST_PORT" >"$tmp/lpc.log" 2>&1
    local rc=$?
    cat "$tmp/lpc.log"
    # 結束碼之外也要求通過訊息，避免伺服器沒跑測試就正常結束
    [ $rc -eq 0 ] && grep -q '全部通過' "$tmp/lpc.log"
}

for id in "${worlds[@]}"; do
    dir=mudlib/worlds/$id
    echo "🌍 $id"
    if [ ! -f "$dir/manifest.json" ]; then
        echo "  ❌ 找不到 $dir/manifest.json"
        failed+=("$id: manifest")
        continue
    fi

    for tool in validate_world audit_schema_usage; do
        step "$tool" python3 "mudlib/tools/$tool.py" "$id"
    done

    run_dir=$dir
    if [[ $id == _* ]]; then
        # 範本的 world_id 是佔位值，改用合法 ID 的副本執行
        copy_id=${id#_}check
        run_dir=$tmp/$copy_id
        cp -r "$dir" "$run_dir"
        python3 - "$run_dir/manifest.json" "$copy_id" <<'PY'
import json, sys
path, world_id = sys.argv[1:]
with open(path, encoding="utf-8") as f:
    manifest = json.load(f)
manifest["world_id"] = world_id
with open(path, "w", encoding="utf-8") as f:
    json.dump(manifest, f, ensure_ascii=False, indent=2)
PY
    fi
    # 舊版世界（engine.no_common）沒有 LPC 測試套件，改由自己的 tests/check.sh 檢查
    if python3 -c 'import json,sys; sys.exit(0 if json.load(open(sys.argv[1], encoding="utf-8")).get("engine", {}).get("no_common") else 1)' "$dir/manifest.json"; then
        echo "  ➖ LPC 測試（舊版世界，由 tests/check.sh 負責）"
    else
        step "LPC 測試" lpc_tests "$run_dir"
    fi

    if [ -f "$dir/tests/check.sh" ]; then
        step "tests/check.sh" bash "$dir/tests/check.sh"
    fi
done

if [ ${#failed[@]} -gt 0 ]; then
    echo "❌ 失敗 ${#failed[@]} 項："
    printf '   %s\n' "${failed[@]}"
    exit 1
fi
echo "✅ ${#worlds[@]} 個世界全部通過"
