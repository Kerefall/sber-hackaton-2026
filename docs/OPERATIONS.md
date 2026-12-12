# Эксплуатация: развёртывание, резервные копии, восстановление

## Развёртывание

### Kubernetes (`deploy/k8s`)

```bash
docker build -t registry.example.ru/pulse/career-assistant:1.0.0 . && docker push registry.example.ru/pulse/career-assistant:1.0.0
kubectl create secret generic pulse-career --from-literal=DATABASE_URL=... --from-literal=JWT_SECRET=...   # см. secret.example.yaml
kubectl apply -k deploy/k8s
kubectl rollout status deploy/pulse-career
```

Перед применением поправьте `PUBLIC_URL`, `CORS_ORIGINS`, имя образа и хост в Ingress.

Что заложено в манифестах:
- **Две реплики и больше.** Лимиты запросов хранятся в Postgres (`RATE_LIMIT_BACKEND=postgres`). Цикл
  уведомлений идёт на каждой реплике, но дубли отсекаются ключами `dedup_key`. Очередь Telegram
  разбирается через `SKIP LOCKED`. Миграции и заполнение пустой базы идут под общей блокировкой.
  Telegram при нескольких репликах — только через вебхук (`TELEGRAM_WEBHOOK_URL`): длинный опрос
  держит одна реплика.
- **Пробы.** `startupProbe` и `readinessProbe` — `/readyz` (503 без связи с базой), `livenessProbe` —
  `/healthz` (только процесс). Поэтому сбой базы выводит поды из балансировки, но не перезапускает их по кругу.
- **Безопасность.** Не root (uid 10001), корневая ФС только для чтения, без capabilities. `APP_ENV=production`:
  сервер не стартует со слабым `JWT_SECRET`, `INTEGRATION_API_KEY` или с `CORS_ORIGINS=*`, а демо-пользователи
  создаются, только если для них заданы пароли `SEED_*_PASSWORD`.
- **Выкатка без простоя.** `maxUnavailable: 0`, PDB `minAvailable: 1`, на завершение запросов 60 секунд
  (поток чата и генерация плана).
- **Метрики.** `/metrics` в формате Prometheus, с `METRICS_TOKEN`; в Ingress закрыт снаружи.

Проверено: `kubectl kustomize deploy/k8s` собирает все объекты. Проверки схем против API-сервера
(`kubectl apply --dry-run=server`) и в реальном кластере не было — на машине разработки кластера нет.

### Одна машина (`deploy/docker-compose.prod.yml`)

```bash
cp deploy/.env.example deploy/.env      # заполните секреты
docker compose -f deploy/docker-compose.prod.yml --env-file deploy/.env up -d --build
```

Postgres не публикуется наружу. API слушает только `127.0.0.1:8080`, перед ним нужен reverse proxy
с TLS (nginx или Caddy) с выключенной буферизацией для `/api/v1/sessions/*/messages/stream`. Каждую ночь
сервис `backup` пишет копию в том `backups`.

## Резервные копии

| Что | Как | Хранение |
|---|---|---|
| Ежедневно | `pg_dump --format=custom` (CronJob `pulse-career-backup` или сервис `backup` в compose), проверка `pg_restore --list`, `sha256` | 14 последних (`BACKUP_KEEP`) |
| Вне кластера | копировать `/backups/*.dump` и `.sha256` в объектное хранилище с версионированием | 90 дней |
| Точнее суток | для RPO меньше суток включите WAL-архивацию (pgBackRest, WAL-G) или используйте управляемый Postgres с PITR | по политике |

Вручную:

```bash
DATABASE_URL=postgres://pulse:...@db:5432/pulse scripts/backup.sh backups
# pg_dump изнутри контейнера с Postgres (адрес — как его видит контейнер):
PG_CONTAINER=project-postgres-1 DATABASE_URL=postgres://pulse:pulse@localhost:5432/pulse scripts/backup.sh backups
```

В копии есть персональные данные студентов: храните их зашифрованными, с тем же доступом, что и к базе.
Ключи `JWT_SECRET` и `INTEGRATION_API_KEY` храните отдельно от копий. Без старого `JWT_SECRET`
восстановленная база работает, просто всем придётся войти заново.

## Восстановление

Восстанавливайте в **новую** базу, проверяйте, затем переключайте сервис. Так рабочая база остаётся
нетронутой, пока не убедитесь, что копия годная.

```bash
createdb -h db -U pulse pulse_restore          # или CREATE DATABASE pulse_restore;
DATABASE_URL=postgres://pulse:...@db:5432/pulse_restore scripts/restore.sh backups/pulse-20261212T003000Z.dump --yes
```

Скрипт сверяет контрольную сумму, отказывается писать в непустую базу (если только не задан `FORCE=1`),
восстанавливает одной транзакцией (при ошибке база остаётся пустой) и печатает число миграций и пользователей.
Целевому Postgres нужно расширение `vector` (образ `pgvector/pgvector:pg16`), а `pg_restore` должен быть той же
или более новой мажорной версии, чем `pg_dump`.

Переключение:
1. Сверьте ключевые числа в новой базе с ожидаемыми (`SELECT count(*) FROM users`, `trajectories`, `applications`).
2. Поменяйте `DATABASE_URL` в секрете и перезапустите поды: `kubectl rollout restart deploy/pulse-career`.
   При старте сервер сам доприменит миграции, если копия старше кода.
3. Проверьте `/readyz`, вход и `scripts/smoke.sh` на стенде.
4. Старую базу удалите только через несколько дней.

Проверено на этой версии: копия базы с данными (пользователи, рассылки, уведомления, флаги, каталог) →
восстановление в пустую базу → построчное совпадение `users` (md5 по id, email и хешу пароля), совпадение
числа строк остальных таблиц, расширение `vector` на месте. Сервер стартовал на восстановленной базе, вход работает.
Отказы тоже проверены: без `--yes`, в непустую базу, ротация оставляет `BACKUP_KEEP` копий.

**Регулярно проверяйте восстановление** — раз в месяц восстанавливайте последнюю копию в пустую базу на
стенде и прогоняйте `scripts/smoke.sh`. Копия, которую ни разу не восстанавливали, — не копия.

## Частые операции

- **Смена `JWT_SECRET`** — все токены станут недействительны, студенты войдут заново. Сделайте при утечке.
- **Смена `INTEGRATION_API_KEY`** — сначала выдайте новый ключ внешним системам, потом поменяйте на сервере.
- **Утёк Telegram-токен** — отзовите его у @BotFather, задайте новый `TELEGRAM_BOT_TOKEN`, перезапустите поды.
- **Нагрузка.** `cmd/loadtest` — нагрузочный прогон (`go run ./cmd/loadtest -h`). Лимиты на пользователя:
  `CHAT_RATE_LIMIT`, `GENERATE_RATE_LIMIT`, `WRITE_RATE_LIMIT`.
- **Журнал.** JSON в stdout. Выгрузки отчётов — сообщение `report exported` (кто и какие листы), рассылки —
  `broadcast sent`. Токены, пароли и секретные ссылки в журнал не пишутся.
