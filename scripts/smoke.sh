#!/usr/bin/env bash
# Смоук-тест: собрать сервер, запустить на живой базе (DATABASE_URL), пройти ключевые эндпоинты.
# Используется в CI; локально: DATABASE_URL=... bash scripts/smoke.sh
set -euo pipefail
B=http://localhost${HTTP_ADDR:-:8080}/api/v1
go build -o /tmp/pulse-server ./cmd/server
/tmp/pulse-server > /tmp/pulse-server.log 2>&1 &
PID=$!
trap 'kill $PID 2>/dev/null || true' EXIT
for _ in $(seq 1 60); do curl -sf "http://localhost${HTTP_ADDR:-:8080}/readyz" >/dev/null && break; sleep 1; done
curl -sf "http://localhost${HTTP_ADDR:-:8080}/readyz"

fail() { echo "SMOKE FAIL: $*"; tail -50 /tmp/pulse-server.log; exit 1; }
json() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"; }

T=$(curl -sf -X POST $B/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"student@pulse.local","password":"student12345"}' | json 'd["token"]') || fail login
H="Authorization: Bearer $T"
curl -sf $B/profile -H "$H" >/dev/null || fail profile
curl -sf "$B/profile/matches?limit=3" -H "$H" | json 'len(d["matches"])' | grep -q 3 || fail matches
curl -sf "$B/profile/compare" -H "$H" | json 'len(d["roles"])' | grep -Eq '^[23]$' || fail compare
SID=$(curl -sf -X POST $B/sessions -H "$H" -H 'Content-Type: application/json' -d '{"mode":"explore"}' | json 'd["session"]["id"]') || fail session
curl -sf -X POST $B/sessions/$SID/messages -H "$H" -H 'Content-Type: application/json' \
  -d '{"text":"Мне нравится разбираться в цифрах, немного знаю Python"}' | json 'd["assistant_message"]["content"]' >/dev/null || fail message
curl -sf -X POST $B/trajectories/generate -H "$H" -H 'Content-Type: application/json' -d "{\"session_id\":\"$SID\"}" \
  | json 'len(d["trajectories"])' | grep -Eq '^[23]$' || fail generate
curl -sf "$B/catalog/search?q=%D0%B0%D0%BD%D0%B0%D0%BB%D0%B8%D1%82%D0%B8%D0%BA%D0%B0" -H "$H" >/dev/null || fail search
curl -sf "http://localhost${HTTP_ADDR:-:8080}/metrics" | grep -q '^pulse_http_requests_total' || fail metrics
if grep -q '"level":"ERROR"' /tmp/pulse-server.log; then fail "errors in server log"; fi
echo "SMOKE OK"
