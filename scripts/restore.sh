#!/usr/bin/env bash
# Восстановление базы из копии scripts/backup.sh.
#
#   DATABASE_URL=postgres://.../pulse_restore scripts/restore.sh backups/pulse-20261212T003000Z.dump --yes
#
# Восстанавливайте в НОВУЮ пустую базу и переключайте на неё сервис (см. docs/OPERATIONS.md).
# Восстановление поверх рабочей базы удаляет её объекты (--clean) — для этого нужен ещё и FORCE=1.
# PG_CONTAINER — как в backup.sh: pg_restore внутри контейнера с Postgres.
set -euo pipefail

: "${DATABASE_URL:?задайте DATABASE_URL базы, в которую восстанавливаем}"
file=${1:?укажите файл копии}
[ "${2:-}" = "--yes" ] || { echo "restore: добавьте --yes, чтобы подтвердить восстановление в $DATABASE_URL" | sed -E 's#://[^@]*@#://***@#' >&2; exit 2; }
[ -f "$file" ] || { echo "restore: нет файла $file" >&2; exit 2; }

if [ -f "$file.sha256" ]; then
  (cd "$(dirname "$file")" && sha256sum --check --status "$(basename "$file").sha256") || { echo "restore: контрольная сумма не совпала" >&2; exit 1; }
fi

pg() {
  if [ -n "${PG_CONTAINER:-}" ]; then docker exec -i "$PG_CONTAINER" "$@"; else "$@"; fi
}

tables=$(pg psql "$DATABASE_URL" -tAc "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'")
if [ "$tables" != "0" ] && [ "${FORCE:-}" != "1" ]; then
  echo "restore: в целевой базе уже есть таблицы ($tables). Восстановите в новую базу или задайте FORCE=1." >&2
  exit 1
fi

pg pg_restore --clean --if-exists --no-owner --no-privileges --single-transaction --exit-on-error \
  --dbname="$DATABASE_URL" < "$file"

pg psql "$DATABASE_URL" -tAc "SELECT 'restore ok: миграций ' || count(*) || ', пользователей ' || (SELECT count(*) FROM users) FROM schema_migrations"
