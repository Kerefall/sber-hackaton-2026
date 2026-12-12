#!/usr/bin/env bash
# Смоук-тест: собрать сервер, запустить на живой базе (DATABASE_URL), пройти ключевые сценарии.
# Используется в CI; локально: DATABASE_URL=... HTTP_ADDR=:8092 bash scripts/smoke.sh
# Нужны go, curl и node.
set -euo pipefail
ADDR=${HTTP_ADDR:-:8080}
ROOT=http://localhost${ADDR}
B=$ROOT/api/v1
TMP=${TMPDIR:-/tmp}
BIN=$TMP/pulse-smoke-server$(go env GOEXE)
LOG=$TMP/pulse-smoke.log

go build -o "$BIN" ./cmd/server
HTTP_ADDR=$ADDR NOTIFY_INTERVAL=0 "$BIN" >"$LOG" 2>&1 &
PID=$!
trap 'kill $PID 2>/dev/null || true' EXIT
for _ in $(seq 1 60); do curl -sf "$ROOT/readyz" >/dev/null && break; sleep 1; done

fail() { echo "SMOKE FAIL: $*"; tail -50 "$LOG"; exit 1; }
# json EXPR — вычислить JS-выражение над JSON со stdin (переменная d)
json() { node -e 'let s="";process.stdin.on("data",c=>s+=c).on("end",()=>{const d=JSON.parse(s);const v=eval(process.argv[1]);if(v===undefined)process.exit(1);console.log(v)})' "$1"; }
# тело — через stdin: в Git Bash на Windows curl портит кириллицу в аргументах командной строки
post() { printf '%s' "$2" | curl -sf -X POST "$B$1" -H "$H" -H 'Content-Type: application/json' --data-binary @-; }
get() { curl -sf "$B$1" -H "$H"; }

curl -sf "$ROOT/readyz" >/dev/null || fail readyz
T=$(curl -sf -X POST "$B/auth/login" -H 'Content-Type: application/json' \
  -d '{"email":"student@pulse.local","password":"student12345"}' | json 'd.token') || fail login
H="Authorization: Bearer $T"

get /profile >/dev/null || fail profile
[ "$(get '/profile/matches?limit=3' | json 'd.matches.length')" = 3 ] || fail matches
get /profile/compare | json 'd.roles.length' | grep -Eq '^[23]$' || fail compare
get '/catalog/search?q=%D0%B0%D0%BD%D0%B0%D0%BB%D0%B8%D1%82%D0%B8%D0%BA%D0%B0' >/dev/null || fail search

SID=$(post /sessions '{"mode":"explore"}' | json 'd.session.id') || fail session
post "/sessions/$SID/messages" '{"text":"Мне нравится разбираться в цифрах, немного знаю Python"}' \
  | json 'd.assistant_message.content' >/dev/null || fail message

TRAJ=$(post /trajectories/generate "{\"session_id\":\"$SID\"}" | json 'd.trajectories[0].id') || fail generate
curl -sf -X PATCH "$B/trajectories/$TRAJ" -H "$H" -H 'Content-Type: application/json' -d '{"status":"active"}' \
  | json 'd.pace.status' >/dev/null || fail accept
post "/trajectories/$TRAJ/rebuild" '{"reason":"progress"}' | json 'd.trajectory.id' >/dev/null || fail rebuild

# В каталоге партнёра мероприятий нет: если список пуст, методист заводит встречу через админку
EV=$(get /catalog/events | json 'd.length ? d[0].id : undefined') || {
  MT=$(curl -sf -X POST "$B/auth/login" -H 'Content-Type: application/json' \
    -d '{"email":"methodist@pulse.local","password":"methodist12345"}' | json 'd.token') || fail methodist-login
  EV=$(printf '%s' '{"title":"Смоук: встреча с экспертом","kind":"meetup","starts_at":"2031-01-15T15:00:00Z","format":"online","capacity":10,"skills":["sql"]}' \
    | curl -sf -X POST "$B/admin/catalog/events" -H "Authorization: Bearer $MT" -H 'Content-Type: application/json' --data-binary @- \
    | json 'd.item.id') || fail event-create
}
post "/events/$EV/registration" '' | json 'd.status' | grep -Eq '^(registered|waitlisted)$' || fail register
get /me/events | json 'd.registrations.length' >/dev/null || fail my-events
get /me/digest | json 'd.text' >/dev/null || fail digest
get /notifications | json 'd.unread' >/dev/null || fail notifications

post /portfolio '{"kind":"project","title":"Смоук-проект","url":"https://example.com"}' | json 'd.id' >/dev/null || fail portfolio
get /resume | json 'd.headline' >/dev/null || fail resume

ATT=$(post /skill-checks/sql/start '' | json 'd.questions.length===6 ? d.attempt_id : undefined') || fail skill-check-start
post "/skill-checks/attempts/$ATT/submit" '{"answers":{}}' | json 'd.total' >/dev/null || fail skill-check-submit
get /skill-checks | json 'd.skills.length' >/dev/null || fail skill-checks
IV=$(post /interviews "{}" | json 'd.questions.length===6 ? d.id : undefined') || fail interview-start
post "/interviews/$IV/answers" '{"n":1,"text":"I study data analysis, built a SQL report for 3 shops and cut manual work by 40 percent."}' \
  | json 'JSON.stringify(d).includes("score") ? 1 : undefined' >/dev/null || fail interview-answer
COURSE=$(get /catalog/courses | json 'd[0].id') || fail courses
post /feedback "{\"target_type\":\"course\",\"target_id\":\"$COURSE\",\"vote\":\"dislike\"}" | json 'd.effect' >/dev/null || fail feedback
get /me/telegram | json 'String(d.available)' >/dev/null || fail telegram-status
get /me/calendar.ics | grep -q "BEGIN:VCALENDAR" || fail calendar
get /me/export | json 'd.data.account.length' >/dev/null || fail export
# итоги, объяснения, устаревшие шаги, собеседование в чате
post /outcomes '{"kind":"internship","company":"Смоук","title":"Стажёр"}' | json 'd.outcome.id' >/dev/null || fail outcome
ROLE=$(get "/trajectories/$TRAJ" | json 'd.role_id') || fail traj-role
get "/explain/role/$ROLE" | json 'd.reasons.length>0 ? d.fit : undefined' >/dev/null || fail explain
get "/trajectories/$TRAJ/stale" | json 'Array.isArray(d.stale) ? 1 : undefined' >/dev/null || fail stale
SID2=$(post /sessions '{"mode":"explore"}' | json 'd.session.id') || fail session2
post "/sessions/$SID2/messages" '{"text":"Давай порепетируем собеседование"}' | json 'd.interview.question.n' | grep -q '^1$' || fail chat-interview
post "/sessions/$SID2/messages" '{"text":"стоп"}' | json 'd.interview ? undefined : 1' >/dev/null || fail chat-interview-stop
# трекер откликов: переход в «собеседование» сам записывает итог
APP=$(post /applications '{"company":"Смоук","title":"Аналитик","status":"applied"}' | json 'd.application.id') || fail application
printf '%s' '{"status":"interview"}' | curl -sf -X PATCH "$B/applications/$APP" -H "$H" -H 'Content-Type: application/json' --data-binary @- \
  | json 'd.outcomes_added[0]' | grep -q interview || fail application-interview
STUDENT=$(get /me | json 'd.id') || fail me-id

# кабинет администратора: сигналы риска, CSV-импорт (проверка без записи), эксперименты
AT=$(curl -sf -X POST "$B/auth/login" -H 'Content-Type: application/json' \
  -d '{"email":"admin@pulse.local","password":"admin12345"}' | json 'd.token') || fail admin-login
H="Authorization: Bearer $AT"
get /admin/risks | json 'JSON.stringify(d).length' >/dev/null || fail risks
# заметки и задачи по студенту, рассылка (только предпросмотр), выгрузка в Excel
post "/admin/students/$STUDENT/notes" '{"kind":"task","body":"Смоук: позвонить студенту"}' | json 'd.id' >/dev/null || fail staff-note
get /admin/tasks | json 'd.open_tasks>0 ? 1 : undefined' >/dev/null || fail staff-tasks
post /admin/broadcasts/preview '{"course_years":[2]}' | json 'd.count>=1 ? 1 : undefined' >/dev/null || fail broadcast-preview
curl -sf "$B/admin/reports/export.xlsx?sheets=overview,students" -H "$H" | head -c 2 | grep -q PK || fail report-xlsx
get /admin/analytics/applications | json 'd.interview>=1 ? 1 : undefined' >/dev/null || fail analytics-applications
get "/admin/import/csv/template?kind=skills" | grep -q "power_bi" || fail csv-template
printf 'id;name;category;aliases\r\nsmoke_skill;Smoke skill;hard;smoke\r\n' \
  | curl -sf -X POST "$B/admin/import/csv?kind=skills&dry_run=1" -H "$H" -H 'Content-Type: text/csv' --data-binary @- \
  | json 'd.valid===1 ? 1 : undefined' >/dev/null || fail csv-import
get /admin/experiments | json 'JSON.stringify(d).length' >/dev/null || fail experiments
get /admin/analytics/ratings | json 'JSON.stringify(d).length' >/dev/null || fail ratings
get /admin/analytics/outcomes | json 'JSON.stringify(d).length' >/dev/null || fail analytics-outcomes
get "/admin/analytics/cohorts?weeks=4" | json 'd.cohorts.length>0 ? 1 : undefined' >/dev/null || fail cohorts
get /admin/catalog/freshness | json 'd.actions.length' >/dev/null || fail freshness
SQ=$(post /admin/skill-questions '{"skill":"sql","tier":2,"topic":"Смоук","text":"Какой оператор отбирает строки по условию в запросе?","options":["WHERE","ORDER BY","GROUP BY","LIMIT"],"answer":0,"explain":"WHERE фильтрует строки до группировки и сортировки."}' | json 'd.check.errors.length===0 ? d.id : undefined') || fail skill-question
post "/admin/skill-questions/$SQ/review" '{"decision":"reject","note":"смоук"}' | json 'd.status' | grep -q rejected || fail skill-question-review

# методист: каталог доступен, данные студентов — нет
MT=$(curl -sf -X POST "$B/auth/login" -H 'Content-Type: application/json' \
  -d '{"email":"methodist@pulse.local","password":"methodist12345"}' | json 'd.token') || fail methodist-login
curl -sf "$B/admin/catalog/freshness" -H "Authorization: Bearer $MT" >/dev/null || fail methodist-catalog
[ "$(curl -s -o /dev/null -w '%{http_code}' "$B/admin/students" -H "Authorization: Bearer $MT")" = 403 ] || fail methodist-students

curl -sf "$ROOT/metrics" | grep -q '^pulse_http_requests_total' || fail metrics
if grep -q '"level":"ERROR"' "$LOG"; then fail "errors in server log"; fi
echo "SMOKE OK"
