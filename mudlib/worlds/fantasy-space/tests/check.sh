#!/usr/bin/env bash
# 舊版世界沒有 LPC 測試套件：以單機模式跑登入整合測試（guest 登入、創角保護、email 認證），
# 多世界 gateway 的啟動與登入由 Go 測試 TestLegacyWorldGuestLoginThroughGateway 負責。
# 由 scripts/test-worlds.sh 呼叫，需先 make mudhub。
#
# 世界目錄複製到暫存位置並設成唯讀再測：正式環境的檔案系統是唯讀的，
# 任何寫進世界目錄的程式（沒列在 manifest 的 engine.writable_paths）都會在這裡露出來。
set -e
here="$(cd "$(dirname "$0")/.." && pwd)"
repo="$(cd "$here/../../.." && pwd)"
work="$(mktemp -d)"
trap 'chmod -R u+w "$work" 2>/dev/null; rm -rf "$work"' EXIT
cp -a "$here" "$work/fantasy-space"
chmod -R a-w "$work/fantasy-space"
cd "$repo/mudos"
go run ./cmd/test-fs/main.go -port "${TEST_PORT:-28765}" -mudlib "$work/fantasy-space" -bin "$repo/bin/mudhub"
