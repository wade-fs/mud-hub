#!/usr/bin/env bash
# 舊版世界沒有 LPC 測試套件：以單機模式跑登入整合測試（guest 登入、創角保護），
# 多世界 gateway 的啟動與登入由 Go 測試 TestLegacyWorldGuestLoginThroughGateway 負責。
# 由 scripts/test-worlds.sh 呼叫，需先 make mudhub。
set -e
cd "$(dirname "$0")/../../../../mudos"
go run ./cmd/test-fs/main.go -port "${TEST_PORT:-28765}"
