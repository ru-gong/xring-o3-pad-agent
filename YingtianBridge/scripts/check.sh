#!/bin/bash
# macOS build/test workflow. No adb, no installation or app startup.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p build
command -v python3 >/dev/null
python3 -I -B scripts/check_handoff.py
python3 -I -B scripts/test_bridge_stdio.py
# A disposable, socket-only cluster exercises the read-only SQL. Never use a
# running database or inherit a server from PGHOST.
if [ -z "${YTB_TEST_POSTGRES_BIN:-}" ]; then
    for dir in /opt/homebrew/opt/postgresql@18/bin /usr/local/opt/postgresql@18/bin; do
        if [ -x "$dir/initdb" ] && [ -x "$dir/postgres" ]; then
            export YTB_TEST_POSTGRES_BIN="$dir"
            break
        fi
    done
fi
: "${YTB_TEST_POSTGRES_BIN:?Set an absolute PostgreSQL bin directory for the disposable cluster test}"
go mod verify
go vet ./...
go test -race -count=1 -cover -timeout=180s -json ./... >build/tests-go.jsonl || {
    grep -E '"Action":"fail"|--- FAIL|WARNING: DATA RACE' build/tests-go.jsonl
    exit 1
}
python3 -B - <<'PY'
import collections,json
counts=collections.Counter()
for row in open("build/tests-go.jsonl"):
    result=json.loads(row)
    if result.get("Action")=="skip":
        raise SystemExit("unexpected skipped test: "+str(result))
    name=result.get("Test","")
    if name and "/" not in name and result["Action"]=="pass":
        counts[result["Package"]]+=1
print("Go",sum(counts.values()),dict(counts))
PY
(cd mac && swift test --scratch-path ../build/swift) 2>&1 | tee build/swift-tests.log
bash mac/build.sh 2>&1 | tee build/mac-build.log
bash scripts/pad-build-check.sh 2>&1 | tee build/pad-build.log
bash scripts/package.sh
