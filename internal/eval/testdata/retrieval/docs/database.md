# Database

## Migrations

Schema changes are goose migrations, applied at startup. They must be
backward compatible with the previous release, because old and new pods
run side by side during a rollout.

## Backups

PostgreSQL is backed up nightly with point-in-time recovery for seven
days. Restores are tested every quarter.

## Connections

Services use a pool of at most twenty connections each; PgBouncer sits in
front of the primary.
