# Сквозной демо-сценарий: студент общается с ассистентом, получает траектории, отмечает прогресс;
# куратор смотрит аналитику. Запуск: powershell -ExecutionPolicy Bypass -File scripts\demo.ps1
param(
    [string]$Base = "http://localhost:8080/api/v1",
    [string]$Email = "student@pulse.local",
    [string]$Password = "student12345"
)
$ErrorActionPreference = "Stop"
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

function Call($Method, $Path, $Body = $null, $Token = $null) {
    $headers = @{}
    if ($Token) { $headers["Authorization"] = "Bearer $Token" }
    $params = @{ Method = $Method; Uri = "$Base$Path"; Headers = $headers; ContentType = "application/json; charset=utf-8" }
    if ($null -ne $Body) { $params["Body"] = [System.Text.Encoding]::UTF8.GetBytes(($Body | ConvertTo-Json -Depth 10)) }
    Invoke-RestMethod @params
}

Write-Host "== Вход студента" -ForegroundColor Cyan
$auth = Call POST "/auth/login" @{ email = $Email; password = $Password }
$t = $auth.token
$p = Call GET "/profile" $null $t
Write-Host ("Полнота профиля: {0}; не хватает: {1}" -f $p.completeness, ($p.missing -join ", "))

Write-Host "`n== Подбор ролей до диалога" -ForegroundColor Cyan
(Call GET "/profile/matches?limit=3" $null $t).matches | ForEach-Object { "{0,-40} {1}" -f $_.title, $_.score }

Write-Host "`n== Новая беседа" -ForegroundColor Cyan
$s = Call POST "/sessions" @{ mode = "explore" } $t
$sid = $s.session.id
Write-Host "Пульс: $($s.messages[0].content)"

$replies = @(
    "Мне нравится разбираться в цифрах и находить закономерности, люблю математику и немного пишу на Python",
    "Для меня важно, чтобы работа была удалённой и был карьерный рост. Хорошо знаю Excel",
    "Аналитик данных звучит интересно! А вот продажи мне не нравятся. Готов уделять 8 часов в неделю, лучше онлайн",
    "Покажи варианты, с чего начать?"
)
foreach ($text in $replies) {
    Write-Host "`nСтудент: $text" -ForegroundColor Yellow
    $r = Call POST "/sessions/$sid/messages" @{ text = $text } $t
    Write-Host "Пульс: $($r.assistant_message.content)"
    Write-Host ("  [этап: {0}; профиль: {1}; изменения: {2}]" -f $r.state.stage, $r.profile_completeness, ($r.profile_changes -join "; ")) -ForegroundColor DarkGray
}

Write-Host "`n== Генерация траекторий" -ForegroundColor Cyan
$g = Call POST "/trajectories/generate" @{ session_id = $sid; count = 3 } $t
Write-Host "Источник: $($g.source)"
foreach ($tr in $g.trajectories) {
    Write-Host ("`n[{0}] {1} — соответствие {2}" -f $tr.kind, $tr.title, $tr.match_score) -ForegroundColor Green
    Write-Host "  $($tr.rationale)"
    $tr.steps | ForEach-Object { "   {0}. ({1}) {2}  [нед. {3}-{4}]" -f $_.order, $_.kind, $_.title, $_.week_from, $_.week_to }
}

Write-Host "`n== Принимаем первую траекторию и закрываем шаг-курс" -ForegroundColor Cyan
$first = $g.trajectories[0]
$null = Call PATCH "/trajectories/$($first.id)" @{ status = "active" } $t
$course = $first.steps | Where-Object { $_.kind -eq "course" } | Select-Object -First 1
if ($course) {
    $upd = Call PATCH "/steps/$($course.id)" @{ status = "done" } $t
    Write-Host "Прогресс траектории: $($upd.progress)"
}

Write-Host "`n== Кабинет куратора" -ForegroundColor Cyan
$c = Call POST "/auth/login" @{ email = "curator@pulse.local"; password = "curator12345" }
Call GET "/admin/analytics/overview" $null $c.token | ConvertTo-Json -Depth 4
Call GET "/admin/analytics/funnel" $null $c.token | ConvertTo-Json
