#!/bin/sh
# Restore a backup made by deploy/backup.sh into the stack. This REPLACES
# the current database and knowledge repositories. Run it in the directory
# "dolphin hub init" set up:
#
#   ./restore.sh backups/dolphin-<timestamp>.sql.gz backups/dolphin-<timestamp>-data.tar.gz
#
# (In the repository, "task restore" runs it with the right COMPOSE.)
set -eu

SQL=${1:?usage: restore.sh <dump.sql.gz> <data.tar.gz>}
DATA=${2:?usage: restore.sh <dump.sql.gz> <data.tar.gz>}
COMPOSE=${COMPOSE:-"docker compose"}
# The image the knowledge volume is handed to, pinned by digest.
HELPER_IMAGE=${HELPER_IMAGE:-alpine:3@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc}
[ -f "$SQL" ] && [ -f "$DATA" ] || { echo "backup files not found" >&2; exit 1; }
# Check both files before anything is replaced: a damaged dump would
# otherwise be restored as far as it reads, and leave half a database.
gzip -t "$SQL" || { echo "$SQL is damaged or not a gzip file; nothing was changed" >&2; exit 1; }
gunzip -c "$SQL" | head -c 1 | grep -q . || { echo "$SQL is empty; nothing was changed" >&2; exit 1; }
gzip -t "$DATA" || { echo "$DATA is damaged or not a gzip file; nothing was changed" >&2; exit 1; }
tar -tzf "$DATA" | grep -q '^knowledge' || { echo "$DATA holds no knowledge directory; nothing was changed" >&2; exit 1; }
DATA_DIR=$(cd "$(dirname "$DATA")" && pwd)
DATA_FILE=$(basename "$DATA")

printf 'This replaces the current database and knowledge. Type "restore" to continue: '
read -r answer
[ "$answer" = "restore" ] || { echo "Cancelled."; exit 1; }

HUB=$($COMPOSE ps -aq hub)
[ -n "$HUB" ] || { echo "no hub container; run docker compose up -d once first" >&2; exit 1; }

echo "Stopping the hub..."
$COMPOSE stop hub

echo "Restoring the database..."
$COMPOSE up -d postgres
# In one transaction: if the dump fails part of the way, the database is
# left as it was, not half replaced.
gunzip -c "$SQL" | $COMPOSE exec -T postgres psql -U dolphin -d dolphin --quiet --single-transaction --set ON_ERROR_STOP=1 --output=/dev/null || {
  echo "The database was not restored and is as it was. The hub is stopped; start it with: $COMPOSE up -d hub" >&2
  exit 1
}

echo "Restoring the knowledge repositories..."
# The stopped hub container still names its data volume.
docker run --rm --volumes-from "$HUB" -v "$DATA_DIR:/in:ro" "$HELPER_IMAGE" sh -euc '
  rm -rf /data/knowledge
  tar -xzf "/in/'"$DATA_FILE"'" -C /data
  mkdir -p /data/knowledge
  chown -R 65532:65532 /data
'

echo "Starting the hub; it reconciles the records with the history on start..."
$COMPOSE up -d hub
