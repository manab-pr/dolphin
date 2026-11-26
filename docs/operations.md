# Operating the hub

## Run it

```sh
cp .env.example .env          # set POSTGRES_PASSWORD (letters and digits only)
make up                       # hub on 127.0.0.1:8080, PostgreSQL internal only
make bootstrap ORG=acme ORG_NAME="Acme" EMAIL=you@acme.com NAME="You"
```

`bootstrap` prints the first admin's token once. Store it.

The hub listens on this machine only. To let other machines reach it, use the TLS proxy:

```sh
# in .env
DOLPHIN_DOMAIN=hub.acme.internal
DOLPHIN_TLS=internal          # or an email address for a public name with Let's Encrypt

docker compose -f deploy/docker-compose.yml --env-file .env --profile tls up -d --build
```

With `DOLPHIN_TLS=internal`, Caddy signs the certificate with its own authority. Clients must trust its root certificate:

```sh
docker compose -f deploy/docker-compose.yml --env-file .env cp proxy:/data/caddy/pki/authorities/local/root.crt ./dolphin-root.crt
```

Install `dolphin-root.crt` in each developer's system trust store, or point `NODE_EXTRA_CA_CERTS` at it for Node-based agents.

## Onboard people

As an org admin, with `DOLPHIN_URL` and `DOLPHIN_TOKEN` set:

```sh
curl -s -H "Authorization: Bearer $DOLPHIN_TOKEN" -d '{"slug":"core","name":"Core"}' $DOLPHIN_URL/v1/projects
curl -s -H "Authorization: Bearer $DOLPHIN_TOKEN" -d '{"email":"alice@acme.com","name":"Alice"}' $DOLPHIN_URL/v1/users
curl -s -X PUT -H "Authorization: Bearer $DOLPHIN_TOKEN" -d '{"role":"contributor"}' $DOLPHIN_URL/v1/projects/core/members/<user-id>
dolphin token issue --kind human --label "alice laptop" --user <user-id> --days 90
```

Give Alice her human token. She issues her own agent tokens (see [agents.md](agents.md)).

Roles, per project, each including the ones before it:

| Role | Can |
|---|---|
| reader | read documents, notes, proposals |
| contributor | add notes, propose changes |
| approver | approve and reject proposals (human token only) |
| admin | manage the project's members |

An org admin can do everything in every project. A project is created with self-approval off: a proposer cannot approve their own change. Pass `"allow_self_approval": true` when creating a project that has a single maintainer.

## Review proposals

```sh
dolphin proposals --project core          # pending ones
dolphin review <proposal-id>              # rationale and diff
dolphin approve <proposal-id> --note "..."
dolphin reject <proposal-id> --reason "..."
```

An update records the document version it was based on. If the document changed since, approval fails with a conflict rather than silently undoing the other change; the proposer reads the current version and proposes again.

## Back up and restore

```sh
deploy/backup.sh backups/
deploy/restore.sh backups/dolphin-<stamp>.sql.gz backups/dolphin-<stamp>-data.tar.gz
```

Back up both parts together. PostgreSQL holds people, tokens, proposals, notes, the audit log and the search index. The data volume holds the approved knowledge as Git repositories, which are the source of truth for documents. The backup dumps the database first and then copies the repositories, so on restore the repositories can only be ahead; the hub records any approval it finds in the history and rebuilds the search index from the repositories when it starts.

Test a restore before you need one.

## Consistency and recovery

Every approval commits to the org's repository first, then records the approval and updates the index in one database transaction. If the hub stops between the two, the commit names its proposal, and the hub records the approval the next time it reconciles: at startup, every minute, and before every approval. You can lose the whole search index and the hub rebuilds it from the repositories.

Run one hub instance. The repositories are on its local disk and writes are serialised in process.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `DOLPHIN_DATABASE_URL` | required | PostgreSQL connection URL |
| `DOLPHIN_DATA_DIR` | `./data` (`/data` in the image) | Where the knowledge repositories live |
| `DOLPHIN_HTTP_ADDR` | `:8080` | Listen address |
| `DOLPHIN_AUTO_MIGRATE` | `true` | Apply schema migrations at startup |
| `DOLPHIN_RATE_LIMIT` | `20` | Requests per second per token, bursts of twice that; `0` turns it off |
| `DOLPHIN_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `DOLPHIN_LOG_FORMAT` | `json` | `json` or `text` |
