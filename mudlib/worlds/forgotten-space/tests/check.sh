#!/usr/bin/env bash
# 本世界專屬檢查，由 scripts/test-worlds.sh 呼叫
set -e
cd "$(dirname "$0")/.."
python3 tests/quests/novel_mud_sync_audit.py
python3 tests/quests/traceability_audit.py
python3 tests/quests/world_liveness_audit.py .
python3 tests/quests/quest_audit.py .
