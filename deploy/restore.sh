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
[ -f "$SQL" ] && [ -f "$DATA" ] || { echo "backup files not found" >&2; exit 1; }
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
gunzip -c "$SQL" | $COMPOSE exec -T postgres psql -U dolphin -d dolphin --quiet --set ON_ERROR_STOP=1 --output=/dev/null

echo "Restoring the knowledge repositories..."
# The stopped hub container still names its data volume.
docker run --rm --volumes-from "$HUB" -v "$DATA_DIR:/in:ro" alpine:3 sh -euc '
  rm -rf /data/knowledge
  tar -xzf "/in/'"$DATA_FILE"'" -C /data
  mkdir -p /data/knowledge
  chown -R 65532:65532 /data
'

echo "Starting the hub; it reconciles the records with the history on start..."
$COMPOSE up -d hub
