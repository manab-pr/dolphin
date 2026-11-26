#!/bin/sh
# Back up a running dolphin stack: the database and the knowledge
# repositories. Run from the repository root:
#
#   deploy/backup.sh [output-directory]
#
# It writes dolphin-<timestamp>.sql.gz and dolphin-<timestamp>-data.tar.gz.
#
# Order matters. The database is dumped first and the repositories copied
# second, so the copy can only be ahead of the dump, never behind. On
# restore the hub reconciles: an approval committed after the dump is
# recorded again from the commit itself.
set -eu

OUT=${1:-backups}
COMPOSE=${COMPOSE:-"docker compose -f deploy/docker-compose.yml --env-file .env"}
PROJECT=${COMPOSE_PROJECT_NAME:-dolphin}
STAMP=$(date -u +%Y%m%dT%H%M%SZ)
mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)

echo "Dumping the database..."
$COMPOSE exec -T postgres pg_dump -U dolphin -d dolphin --format=plain --no-owner --clean --if-exists \
  | gzip > "$OUT/dolphin-$STAMP.sql.gz"

# Within each repository, copy the references before the objects. Objects
# are written before a reference moves and are never removed, so every
# object a copied reference points to is in the copied objects.
echo "Copying the knowledge repositories..."
docker run --rm -v "${PROJECT}_hubdata:/data:ro" -v "$OUT:/out" alpine:3 sh -euc '
  cd /data
  list=$(mktemp)
  for repo in knowledge/*.git; do
    [ -d "$repo" ] || continue
    for f in HEAD config packed-refs refs; do
      if [ -e "$repo/$f" ]; then echo "$repo/$f"; fi
    done
    echo "$repo/objects"
  done > "$list"
  out="/out/dolphin-'"$STAMP"'-data.tar.gz"
  if [ -s "$list" ]; then
    tar -czf "$out" -T "$list"
  else
    # No knowledge yet: archive an empty knowledge directory.
    mkdir -p /tmp/empty/knowledge
    tar -czf "$out" -C /tmp/empty knowledge
  fi
'

echo "Wrote:"
ls -l "$OUT/dolphin-$STAMP.sql.gz" "$OUT/dolphin-$STAMP-data.tar.gz"
