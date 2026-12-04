# Operating the hub

## Run it

A server needs Docker with the Compose plugin, and the `dolphin` CLI:

```sh
curl -fsSL https://raw.githubusercontent.com/manab-pr/dolphin/main/install.sh | sh
dolphin hub init --domain hub.acme.com --acme-email ops@acme.com
```

`hub init` asks for the org's name and the first admin, then:

1. writes a directory (`./dolphin-hub` unless `--dir` says otherwise) holding `docker-compose.yml`, a `.env` with generated secrets (mode 0600), a `Caddyfile`, and `backup.sh` and `restore.sh`;
2. pulls the published images (`ghcr.io/manab-pr/dolphin` at the CLI's own version) and starts the stack, waiting until every service is healthy;
3. creates the org and its admin, and prints the admin's token once. Store it.

No copy of the repository is needed. Running `hub init` again in the same directory keeps the `.env` and the files, starts the stack, and does not create a second admin.

| Flag | Default | Meaning |
|---|---|---|
| `--domain` | none | DNS name served over HTTPS by Caddy. Without it, the hub answers on `127.0.0.1` only. |
| `--acme-email` | none | Get a Let's Encrypt certificate. The name must resolve to the server, and the HTTPS port must be reachable. Without it, Caddy uses its own certificate authority (below). |
| `--port`, `--https-port` | 8080, 443 | Ports on the server |
| `--mem0`, `--embeddings-key`, `--embeddings-url` | off | Also run [Mem0](mem0.md) |
| `--project-name`, `--dir` | `dolphin`, `./dolphin-hub` | Give each hub on one server its own, with its own ports, for example one per org |
| `--version` | the CLI's version | Image version |
| `--no-start` | | Only write the files |

Everyday commands, in the deployment directory:

```sh
docker compose ps                 # status
docker compose logs -f hub        # logs
./backup.sh                       # back up (see below)
# upgrade: set DOLPHIN_VERSION in .env, then
docker compose pull && docker compose up -d
```

Optional parts are Compose profiles, chosen with `COMPOSE_PROFILES` in `.env`; `hub init` sets them:

| Profile | Adds |
|---|---|
| `tls` | Caddy in front of the hub, so other machines can reach it over HTTPS |
| `mem0` | Mem0, so agents find notes by meaning; see [mem0.md](mem0.md) |

### From the repository

To run the hub from source while developing, you need Docker and [Task](https://taskfile.dev). `task up` adds `deploy/docker-compose.build.yml`, which builds the images instead of pulling them:

```sh
cp .env.example .env          # set POSTGRES_PASSWORD (letters and digits only)
task up                       # hub on 127.0.0.1:8080, PostgreSQL internal only
task bootstrap ORG=acme ORG_NAME="Acme" EMAIL=you@acme.com NAME="You"
```

With `DOLPHIN_TLS=internal`, Caddy signs the certificate with its own authority. Clients must trust its root certificate:

```sh
docker compose cp proxy:/data/caddy/pki/authorities/local/root.crt ./dolphin-root.crt   # in the deployment directory
```

Install `dolphin-root.crt` in each developer's system trust store, or point `NODE_EXTRA_CA_CERTS` at it for Node-based agents.

## Onboard people

As an org admin, with `DOLPHIN_URL` and `DOLPHIN_TOKEN` set:

```sh
dolphin project create core --name "Core"
dolphin users add --email alice@acme.com --name "Alice"          # prints her user id
dolphin project add-member <user-id> --role contributor -p core
dolphin token issue --kind human --label "alice laptop" --user <user-id> --days 90
```

Give Alice her human token, the hub's URL and the [user guide](user-guide.md). She installs the CLI and runs `dolphin connect`, which gives each of her agents its own agent token (see [agents.md](agents.md)).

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

In the deployment directory:

```sh
./backup.sh                                   # writes to backups/
./restore.sh backups/dolphin-<stamp>.sql.gz backups/dolphin-<stamp>-data.tar.gz
```

From the repository, `task backup` and `task restore DB=... DATA=...` run the same scripts. Copy backups off the server, for example with a nightly cron job running `./backup.sh` and then `rsync`. Back up `.env` too, somewhere safe: it holds the database password.

Back up both parts together. PostgreSQL holds people, tokens, proposals, notes, the audit log and the search index. The data volume holds the approved knowledge as Git repositories, which are the source of truth for documents. The backup dumps the database first and then copies the repositories, so on restore the repositories can only be ahead; the hub records any approval it finds in the history and rebuilds the search index from the repositories when it starts.

Test a restore before you need one.

Mem0's data is not backed up: it is a copy of the notes in the database. After restoring, or if Mem0's volumes are lost, run `docker compose run --rm hub memory resync` in the deployment directory (`task memory:resync` from the repository).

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
| `DOLPHIN_MEM0_URL` | empty (off) | Mem0 server for finding notes by meaning; see [mem0.md](mem0.md) |
| `DOLPHIN_MEM0_API_KEY` | required with `DOLPHIN_MEM0_URL` | Sent to Mem0 as `X-API-Key` |

## Commands

The hub's binary has these commands. In Compose, run them as `docker compose -f deploy/docker-compose.yml --env-file .env run --rm hub <command>`; the common ones have tasks.

| Command | Task | Does |
|---|---|---|
| `hub serve` | `task up` | Run the server (the image's default) |
| `hub migrate` | | Apply schema migrations and exit |
| `hub bootstrap` | `task bootstrap` | Create the first org and admin |
| `hub memory sync` | `task memory:sync` | Copy new notes to Mem0 and remove stale ones now |
| `hub memory resync` | `task memory:resync` | Copy every active note to Mem0 again |
