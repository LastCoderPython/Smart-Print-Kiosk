#!/bin/bash
# Nightly Postgres backup with 14-day retention. Run from cron:
#   0 2 * * *  /opt/print-kiosk/infra/production/backup.sh
set -euo pipefail
cd "$(dirname "$0")"

BACKUP_DIR="./backups"
mkdir -p "$BACKUP_DIR"
STAMP=$(date -u +%Y%m%dT%H%M%SZ)

docker compose exec -T postgres pg_dump -U kiosk kiosk | gzip > "${BACKUP_DIR}/kiosk-${STAMP}.sql.gz"

# Retention: keep the last 14
ls -1t "${BACKUP_DIR}"/kiosk-*.sql.gz | tail -n +15 | xargs -r rm --

echo "$(date -u +%FT%TZ) backup written: kiosk-${STAMP}.sql.gz ($(du -h "${BACKUP_DIR}/kiosk-${STAMP}.sql.gz" | cut -f1))"
