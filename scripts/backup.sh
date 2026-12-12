#!/usr/bin/env bash
# Резервная копия базы: pg_dump в формате custom, проверка архива, контрольная сумма, ротация.
#
#   DATABASE_URL=postgres://... scripts/backup.sh [папка]          # папка по умолчанию — backups
#   PG_CONTAINER=project-postgres-1 DATABASE_URL=postgres://pulse:pulse@localhost:5432/pulse \
#     scripts/backup.sh                                            # pg_dump из контейнера с Postgres
#
# BACKUP_KEEP — сколько последних копий хранить (по умолчанию 14).
# В режиме PG_CONTAINER адрес в DATABASE_URL — как его видит контейнер (обычно localhost:5432).
set -euo pipefail

: "${DATABASE_URL:?задайте DATABASE_URL}"
dir=${1:-backups}
keep=${BACKUP_KEEP:-14}
mkdir -p "$dir"

pg() { # запуск утилиты Postgres локально или внутри контейнера
  if [ -n "${PG_CONTAINER:-}" ]; then docker exec -i "$PG_CONTAINER" "$@"; else "$@"; fi
}

ts=$(date -u +%Y%m%dT%H%M%SZ)
out="$dir/pulse-$ts.dump"
trap 'rm -f "$out.part"' EXIT

pg pg_dump --format=custom --no-owner --no-privileges --dbname="$DATABASE_URL" > "$out.part"
# архив должен читаться и содержать таблицы сервиса
if ! pg pg_restore --list < "$out.part" | grep -q "TABLE public schema_migrations"; then
  echo "backup: архив не читается или в нём нет таблиц сервиса" >&2
  exit 1
fi
mv "$out.part" "$out"
(cd "$dir" && sha256sum "$(basename "$out")" > "$(basename "$out").sha256")

# ротация: оставляем $keep последних
ls -1t "$dir"/pulse-*.dump 2>/dev/null | tail -n +$((keep + 1)) | while read -r f; do rm -f -- "$f" "$f.sha256"; done

echo "backup ok: $out ($(du -h "$out" | cut -f1))"
