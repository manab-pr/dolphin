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
| `--project-name`, `--dir` | `dolphin`, `./dolphin-hub` | Give each hub on one server its own, with its own ports, for example one per org |
| `--version` | the CLI's version | Image version |
| `--embeddings-model`, `--embeddings-url`, `--embeddings-key` | off | Find knowledge by meaning; see [Search by meaning](#search-by-meaning) |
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

### On Render

`render.yaml` at the repository's root is a [Render Blueprint](https://render.com/docs/infrastructure-as-code). It builds the hub from `deploy/Dockerfile` and runs one instance with a 1 GB persistent disk at `/data`, next to a Render Postgres 17 database that only Render services can reach. Render serves it over HTTPS at `https://<service>.onrender.com`.

1. In Render, choose **New > Blueprint** and pick this repository (or your fork).
2. Render asks for the first org and admin: `DOLPHIN_BOOTSTRAP_ORG_SLUG`, `_ORG_NAME`, `_ADMIN_EMAIL` and `_ADMIN_NAME`.
3. When the deploy finishes, find this line in the service's logs: `the first admin can log in`. It gives the command, `dolphin login https://<service>.onrender.com`, and a one-time invite code. Run the command on your machine and enter the code. Then [onboard people](#onboard-people) as usual.

What to know:

- **Cost.** The hub needs a paid instance (`starter`), because free web services have no persistent disk, and the approved knowledge lives on it as Git repositories. Add the disk (0.25 USD per GB a month) and the database (`basic-256mb`). Free Render databases expire after 30 days.
- **One instance.** A Render disk belongs to one instance, which is what the hub needs anyway. Adding a disk also means deploys have a short downtime.
- **The first admin.** With the `DOLPHIN_BOOTSTRAP_*` settings, the hub creates the org and its admin when it first starts, which needs no shell. It logs an invite code rather than a token: the code works once, within 7 days, so once you have used it, it is useless to anyone who reads the logs. Whenever the admin has no usable token and no pending invite, such as after the code expired unused, a restart logs a new one. Once you are logged in, you may remove the settings.
- **Addresses.** The hub listens on the `PORT` Render gives it. Links in notices and the single sign-on callback use the service's address (`RENDER_EXTERNAL_URL`). With a custom domain, set `DOLPHIN_PUBLIC_URL` to it.
- **Backups.** Render snapshots the disk every 24 hours and keeps each snapshot for 7 days; restore one from the service's **Disk** page. Paid databases get point-in-time recovery (3 days on the Hobby workspace plan, 7 on Pro). Restore both to about the same time: if the repositories are ahead of the database, the hub records the missing approvals when it starts (see [Consistency and recovery](#consistency-and-recovery)). For longer retention, keep your own copies, as in [Back up and restore](#back-up-and-restore).
- **Root in the container.** Render mounts the disk owned by root, so `render.yaml` builds the image on `gcr.io/distroless/static-debian12` (setting `HUB_RUNTIME_IMAGE`), which runs as root, instead of the default unprivileged image.
- **No shell.** The image has no shell, so Render's shell and SSH do not work with it; use the logs, and the `dolphin` CLI from your machine.
- Set other settings, such as [embeddings](#search-by-meaning), [chat notices](#tell-approvers-in-a-chat-channel) or [single sign-on](#single-sign-on), in the service's **Environment** page.

## Onboard people

As an org admin, logged in with `dolphin login <hub-url>` (paste the admin token that `hub init` or `hub bootstrap` printed):

```sh
dolphin project create core --name "Core"
dolphin invites add alice@acme.com --name "Alice" -p core --role contributor
```

`invites add` prints a code. Send it to Alice with the hub's URL and the [user guide](user-guide.md). She installs the CLI, runs `dolphin login <hub-url>` and enters the code, which creates her user, makes her a contributor in `core` and gives her machine a human token of its own. Then she runs `dolphin connect`, which gives each of her agents its own agent token (see [agents.md](agents.md)).

About invite codes:

- A code works once, for 7 days unless `--days` says otherwise (at most 30). Only its SHA-256 is stored; it is shown once.
- The token a login issues lasts 90 days (`dolphin login --days`). When it expires, or on a new machine, invite the person again: an invite for an existing user needs no `--name`, and its role never lowers the one they have.
- `dolphin invites` lists invites and their state (pending, used, revoked or expired); `dolphin invites revoke <id>` stops an unused one. Creating, revoking and redeeming an invite are all in the audit log.
- The code is the only credential `POST /v1/login` needs, like a password reset link. Send it privately. The hub's rate limit applies to it per client address.

With [single sign-on](#single-sign-on), people can log in without an invite. Without either, an admin can still add a user and issue their first token by hand: `dolphin users add`, `dolphin project add-member` and `dolphin token issue --kind human --user <user-id>`.

### Offboard someone

```sh
dolphin users disable alice@acme.com     # or the user id
```

It takes effect at once. The hub refuses every token of a disabled user, human and agent, web sessions included, and revokes them all, so enabling the person later does not bring back an old token, such as one on a lost laptop. A disabled user cannot log in again: invites, sign-in links and single sign-on all refuse them, and an admin cannot issue them a token or invite them. Everything they wrote stays, with its history and audit trail. It needs an org admin with a human token, and nobody can disable themselves, so an org always keeps an admin. It is audited as `user.disable`, with the number of tokens revoked.

`dolphin users` shows each person's status. `dolphin users enable alice@acme.com` lets them log in again (`user.enable`); they then log in afresh, with an invite or single sign-on, and run `dolphin connect` again. To see or revoke one person's tokens without disabling them, an org admin runs `dolphin token list --user alice@acme.com` and `dolphin token revoke <token-id>`.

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

### The web page

The hub serves a page for reviewing proposals at `/web/` (and `/` sends you there). `dolphin web` opens it signed in; approvers list proposals, read the rationale and diff, and approve, reject or withdraw. It needs nothing to set up. Set `DOLPHIN_PUBLIC_URL` to the address people reach the hub at, such as `https://hub.acme.com`; `hub init --domain` does. Notices then link to the proposal's page.

How signing in works, and why it is safe:

- `dolphin web` asks the hub for a sign-in code with the person's own human token. The code works once, for two minutes, and is kept only in the hub's memory; a restart forgets it. Agent tokens and tokens limited to one project cannot make one.
- Opening the link only shows a **Continue** button, so link previews and mail scanners cannot use the code up. Pressing it trades the code for a human token labelled `web session`, valid for 12 hours, which `dolphin token list` shows and `dolphin token revoke` ends. **Sign out** revokes it.
- The token is kept in an HttpOnly, SameSite=Lax cookie for `/web/`. It is marked Secure when the request came over HTTPS, when the proxy says so with `X-Forwarded-Proto: https` (Caddy in the Compose file does), or when `DOLPHIN_PUBLIC_URL` starts with `https://`.
- Forms refuse cross-site requests. The page has no JavaScript, and its Content-Security-Policy allows nothing but its own style sheet; it cannot be framed. Responses are not cached.
- An invite code also works in the page's sign-in form, so someone can start reviewing without installing the CLI.

Serve the hub over HTTPS for anyone but yourself, as with the CLI.

### Single sign-on

The hub can sign people in through your company's identity provider with OpenID Connect: Okta, Microsoft Entra ID, Google Workspace, Keycloak, Authentik, Dex and others. People then run `dolphin login --sso <hub-url>`, or press **Sign in with single sign-on** on the web page. Invites keep working alongside it.

1. At the provider, register a web application. Its redirect (callback) URI is your `DOLPHIN_PUBLIC_URL` followed by `/web/sso/callback`, such as `https://hub.acme.com/web/sso/callback`. Give it the `openid`, `email` and `profile` scopes.
2. Set these in `.env`, then `docker compose up -d`:

   ```sh
   DOLPHIN_PUBLIC_URL=https://hub.acme.com
   DOLPHIN_OIDC_ISSUER=https://acme.okta.com          # the provider's issuer URL
   DOLPHIN_OIDC_CLIENT_ID=...
   DOLPHIN_OIDC_CLIENT_SECRET=...
   DOLPHIN_OIDC_ALLOWED_DOMAINS=acme.com              # optional; see below
   ```

   The hub logs `single sign-on is on` with the callback it uses. It reads the provider's settings the first time someone signs in, so it starts even if the provider is down.

Who gets in:

- A person is matched to their account by email address. Someone with an account, from an invite or `dolphin users add`, signs in as it. A disabled account cannot sign in.
- Someone without an account gets one if their email's domain is in `DOLPHIN_OIDC_ALLOWED_DOMAINS` (exact domains, comma-separated; subdomains are not included). A new account belongs to no project: an admin adds them with `dolphin project add-member`, or sends an invite, which adds the role to the existing account. With no allowed domains, only people with an account can sign in.
- The provider must say it verified the address (`email_verified`). Microsoft Entra ID never says so: set `DOLPHIN_OIDC_TRUST_EMAIL=true` for it, which is safe only if people cannot choose their own address there.
- With more than one org on the hub, `DOLPHIN_OIDC_ORG` names the one people sign in to.
- Signing in is audited as `sso.login`, with the provider's subject, and a new account as `user.create`.

How it works: the hub uses the authorization code flow with PKCE and a nonce, and checks the ID token's signature, issuer, audience and expiry. A sign-in must finish within 10 minutes, in the browser that started it, which a short-lived cookie proves. For `dolphin login --sso`, the CLI listens on `127.0.0.1` on a random port, and the hub sends the browser there with a one-time sign-in code, which the CLI trades for a token valid for `--days` (90 by default). The web page gets a 12-hour session, as with `dolphin web`. Removing someone at the provider stops new sign-ins, but tokens they already have stay valid until they expire: 90 days for a CLI login, 12 hours for the web page, and their agents' tokens too. To cut someone off at once, [disable them](#offboard-someone) on the hub as well.

### Tell approvers in a chat channel

The hub can post to a chat channel when a proposal waits for review, and again when it is approved, rejected or withdrawn. Create an incoming webhook for the channel, then set it in `.env` and run `docker compose up -d`:

```sh
DOLPHIN_NOTIFY_WEBHOOK_URL=https://hooks.slack.com/services/...
DOLPHIN_NOTIFY_WEBHOOK_FORMAT=slack
```

| Format | For |
|---|---|
| `slack` (default) | Slack incoming webhooks; also Mattermost, Rocket.Chat and Google Chat, which take the same `{"text": ...}` |
| `discord` | A Discord channel webhook. Mentions such as `@everyone` are turned off. |
| `teams` | A Microsoft Teams workflow that posts webhook requests to a channel (an Adaptive Card) |
| `json` | Your own service: the event, with the proposal's id, kind, path, title, status, rationale, review note and the person's name and email |

A notice names the person, the document, the project and the reason, quoted up to 300 characters, and ends with a link to the proposal on [the web page](#the-web-page) when `DOLPHIN_PUBLIC_URL` is set, or else with `dolphin review <id>`. The chat messages carry no email address and no document text; the `json` format carries email addresses. Treat the webhook URL as a secret: anyone with it can post to the channel. The hub never logs it, only its host.

Notices are best effort. The hub sends them in the background and retries a failure up to three times over about half a minute. It drops a notice if the service still fails, if more than 256 are waiting, or if the hub stops before sending it. The action itself never fails because of a notice. `dolphin proposals` stays the complete list. One webhook serves the whole hub: every org and project posts to it.

## Search by meaning

By default, search and `get_context` match words. With an embedding model, the hub also finds sections and notes by meaning, so "how do we ship?" finds the deploy runbook, and merges both rankings. Any OpenAI-compatible embeddings API works:

| | `DOLPHIN_EMBEDDINGS_MODEL` | `DOLPHIN_EMBEDDINGS_URL` | Where text goes |
|---|---|---|---|
| OpenAI | `text-embedding-3-small` | empty (OpenAI's) | OpenAI; needs `DOLPHIN_EMBEDDINGS_API_KEY` |
| Ollama on the server | `nomic-embed-text` | `http://host.docker.internal:11434/v1` | Nowhere: the server itself |
| vLLM, LM Studio, llama.cpp, others | the model's name | the server's `/v1` address | That server |

Set the variables in `.env` (or give `--embeddings-*` to `hub init`), then `docker compose up -d`. The hub logs whether the API answers, embeds every approved section and active note in the background, and from then on embeds new ones within seconds. Each text is embedded once per model: changing the model embeds everything again and removes the old vectors. Until a text is embedded, and whenever the API fails, search uses keywords alone; it never fails because of embeddings.

Vectors are kept in PostgreSQL with [pgvector](https://github.com/pgvector/pgvector), which the hub needs from this version on, whether embeddings are on or not. The Compose file runs `pgvector/pgvector:pg17-trixie`. It is PostgreSQL 17 with pgvector, built on the same Debian release as `postgres:17`, so an existing data volume opens unchanged. With your own PostgreSQL, install pgvector, or have an administrator run `create extension vector;` in the hub's database before upgrading. Most managed services (RDS, Cloud SQL, Azure, Supabase, Neon) include it.

`task eval` measures search quality on a fixed set of questions, with keywords alone and, when `DOLPHIN_EVAL_EMBEDDINGS_MODEL` (and `_URL`, `_API_KEY`) are set, with that model. Use it to compare models before you choose one.

## Back up and restore

In the deployment directory:

```sh
./backup.sh                                   # writes to backups/
./restore.sh backups/dolphin-<stamp>.sql.gz backups/dolphin-<stamp>-data.tar.gz
```

From the repository, `task backup` and `task restore DB=... DATA=...` run the same scripts. Copy backups off the server, for example with a nightly cron job running `./backup.sh` and then `rsync`. Back up `.env` too, somewhere safe: it holds the database password.

Back up both parts together. PostgreSQL holds people, tokens, proposals, notes, the audit log, the search index and its vectors. The data volume holds the approved knowledge as Git repositories, which are the source of truth for documents. The backup dumps the database first and then copies the repositories, so on restore the repositories can only be ahead; the hub records any approval it finds in the history and rebuilds the search index from the repositories when it starts.

Test a restore before you need one.

## Consistency and recovery

Every approval commits to the org's repository first, then records the approval and updates the index in one database transaction. If the hub stops between the two, the commit names its proposal, and the hub records the approval the next time it reconciles: at startup, every minute, and before every approval. You can lose the whole search index and the hub rebuilds it from the repositories.

Run one hub instance. The repositories are on its local disk and writes are serialised in process.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `DOLPHIN_DATABASE_URL` | required | PostgreSQL connection URL |
| `DOLPHIN_DATA_DIR` | `./data` (`/data` in the image) | Where the knowledge repositories live |
| `DOLPHIN_HTTP_ADDR` | `:$PORT`, or `:8080` | Listen address. Hosts such as Render set `PORT`. |
| `DOLPHIN_AUTO_MIGRATE` | `true` | Apply schema migrations at startup |
| `DOLPHIN_RATE_LIMIT` | `20` | Requests per second per token, bursts of twice that; `0` turns it off |
| `DOLPHIN_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `DOLPHIN_LOG_FORMAT` | `json` | `json` or `text` |
| `DOLPHIN_EMBEDDINGS_MODEL` | empty (off) | Embedding model; turns on [search by meaning](#search-by-meaning) |
| `DOLPHIN_EMBEDDINGS_URL` | `https://api.openai.com/v1` | OpenAI-compatible embeddings API |
| `DOLPHIN_EMBEDDINGS_API_KEY` | empty | Sent as a bearer token; required for OpenAI |
| `DOLPHIN_PUBLIC_URL` | `RENDER_EXTERNAL_URL`, or empty | The address people reach the hub at, such as `https://hub.acme.com`; notices link to [the web page](#the-web-page) with it |
| `DOLPHIN_OIDC_ISSUER` | empty (off) | OpenID Connect issuer URL; turns on [single sign-on](#single-sign-on) and needs `DOLPHIN_PUBLIC_URL` |
| `DOLPHIN_OIDC_CLIENT_ID`, `DOLPHIN_OIDC_CLIENT_SECRET` | empty | The hub's client at the provider |
| `DOLPHIN_OIDC_ORG` | the only org | Org people sign in to |
| `DOLPHIN_OIDC_ALLOWED_DOMAINS` | empty | Email domains whose people get an account on first sign-in |
| `DOLPHIN_OIDC_TRUST_EMAIL` | `false` | Accept addresses the provider does not mark verified |
| `DOLPHIN_BOOTSTRAP_ORG_SLUG`, `_ORG_NAME`, `_ADMIN_EMAIL`, `_ADMIN_NAME` | empty | The first org and admin, created at start, with a one-time invite in the log; for hosts with no shell, such as [Render](#on-render) |
| `DOLPHIN_NOTIFY_WEBHOOK_URL` | empty (off) | Chat webhook to [tell approvers](#tell-approvers-in-a-chat-channel) about proposals |
| `DOLPHIN_NOTIFY_WEBHOOK_FORMAT` | `slack` | `slack`, `discord`, `teams` or `json` |

## Commands

The hub's binary has these commands. In Compose, run them as `docker compose -f deploy/docker-compose.yml --env-file .env run --rm hub <command>`; the common ones have tasks.

| Command | Task | Does |
|---|---|---|
| `hub serve` | `task up` | Run the server (the image's default) |
| `hub migrate` | | Apply schema migrations and exit |
| `hub bootstrap` | `task bootstrap` | Create the first org and admin |
| `hub embeddings sync` | | Embed new sections and notes now, and remove vectors no longer needed |
