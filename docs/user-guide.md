# Using dolphin: a guide for everyone on the team

dolphin keeps everyone's AI agents working from the same engineering knowledge. Claude Code, Codex, Cursor, Antigravity or any other MCP client asks the hub for context before it starts a task, so every agent on the team follows the same conventions, decisions and runbooks.

This guide is for the people who use it day to day. Operators who run the hub should read [operations.md](operations.md).

## On your own (local mode)

You do not need a hub to use dolphin alone. It can keep everything in `~/.dolphin` on your machine:

```sh
dolphin init       # once; uses your git name and email, kept on this machine
dolphin connect    # adds dolphin to every agent it finds
```

Restart your agents. From then on:

- **Agents share knowledge.** What one agent learns (`add_note`), the others see on their next `get_context`.
- **Agents propose; you approve.** Changes to approved documents wait for you: `dolphin proposals`, `dolphin review <id>`, then `dolphin approve <id>`. You may approve your own proposals, but agents can never approve.
- **Every command works.** Without `DOLPHIN_URL`, `dolphin` uses the local store, and there is only one project, so `-p` is never needed.

What to know:

- **Where data lives.** Approved documents are a Git repository in `~/.dolphin/knowledge`; everything else is in `~/.dolphin/dolphin.db`. Back up the whole directory. To keep it elsewhere, set `DOLPHIN_HOME` before `dolphin init` and `dolphin connect`.
- **How agents start it.** Each agent runs `dolphin mcp` itself; there is no server to keep running. If you move or reinstall the `dolphin` binary somewhere else, run `dolphin connect` again.
- **Search by meaning (optional).** With an embedding model, agents find documents and notes by meaning as well as by words. With [Ollama](https://ollama.com), nothing leaves your machine:

  ```sh
  ollama pull nomic-embed-text
  dolphin embeddings set --model nomic-embed-text --url http://localhost:11434/v1
  ```

  For OpenAI, run `DOLPHIN_EMBEDDINGS_API_KEY=sk-... dolphin embeddings set --model text-embedding-3-small`; the text of your documents, notes and searches then goes to OpenAI. `set` tries the API before saving it, embeds everything, and keeps the settings in `~/.dolphin/embeddings.json` (mode 0600). After that, new notes and documents are embedded as they arrive. `dolphin embeddings status` shows what is in use, and `dolphin embeddings off` goes back to keywords.
- **Moving to a team hub later.** Run `dolphin login <hub-url>` with an invite code, then `dolphin connect` again. Local mode's data stays where it is. There is no import yet; push the documents you want to keep as proposals.

The rest of this guide describes a team hub. Everything in it also works in local mode, except managing people and tokens, which you do not need.

## The three things in the hub

| | What it is | Who can change it | What agents do with it |
|---|---|---|---|
| **Approved documents** | Architecture, decisions, conventions, runbooks and references. Stored in Git, so every version is kept. | Anyone may propose a change; a human approver must approve it. | Follow them, and cite them. |
| **Notes** | Short, unverified facts someone or some agent learned: "the staging DB resets on Sundays". | Anyone with the contributor role adds one; it is visible to everyone at once. | Treat them as hints to check, never as rules. |
| **Proposals** | A suggested create, update or delete of an approved document, with a reason. | Contributors and agents propose; approvers approve or reject. | Agents may propose; only people approve. |

A **pinned** document is sent to every agent at the start of every task. Pin the few things nobody should ever miss, such as the error-handling convention or the deploy runbook.

Every approved document has a **citation** like `projects/core/runbooks/deploy.md@9d51a7ac`. It names the file and the exact version, so you can always see what an agent was told.

## Roles

Each person has a role in each project. Each role includes the ones above it.

| Role | Typical person | Can |
|---|---|---|
| reader | anyone who needs the knowledge | read documents, notes and proposals |
| contributor | developers | also add notes and propose changes |
| approver | tech leads, owners of an area | also approve and reject proposals |
| admin | whoever manages the project | also manage the project's members |

An **org admin** can do everything in every project, and adds people to the org.

There are two kinds of token:

- A **human token** is yours. You use it with the `dolphin` command. Only human tokens can approve proposals, dismiss other people's notes or issue tokens.
- An **agent token** is for one AI agent on one machine. It acts as you, with your role, but it can never approve anything. Give each agent its own token, so you can revoke one without touching the others.

## Getting started (developers)

1. **Get an invite.** Ask an org admin for an invite code and the hub's address (see [For admins](#for-admins)). The code works once, within a few days. If your hub uses your company's single sign-on, you may not need one: skip to step 2 and log in with `--sso`.

2. **Install the CLI** (macOS or Linux):

   ```sh
   curl -fsSL https://raw.githubusercontent.com/manab-pr/dolphin/main/install.sh | sh
   ```

   It installs to `~/.local/bin` after checking the download's checksum. On Windows, download `dolphin_windows_amd64.zip` from the project's GitHub releases. Or build it with Go 1.27 or newer: `go build -o ~/.local/bin/dolphin ./cmd/dolphin`.

3. **Log in.**

   ```sh
   dolphin login https://hub.acme.internal          # asks for the invite code
   dolphin login --sso https://hub.acme.internal    # or: your company's single sign-on, in a browser
   ```

   This gives your machine a human token of its own and saves it, with the hub's address, in `~/.dolphin/login.json`, readable only by you. Every command then uses that hub. Check it: `dolphin whoami` and `dolphin projects`. Optionally, put `export DOLPHIN_PROJECT=core` in your shell profile for the project you work in most.

   The token lasts 90 days. When it expires, or on another machine, log in again, with `--sso` or a new invite; the old token is revoked. `dolphin logout` revokes it and forgets the hub. `DOLPHIN_URL` and `DOLPHIN_TOKEN`, if set, take precedence over the login, and the saved token is only ever sent to the hub it came from.

4. **Connect your agents.**

   ```sh
   dolphin connect
   ```

   It finds Claude Code, Codex, Cursor and Antigravity on your machine, gives each one its own agent token, and adds the hub to its settings. `dolphin connect codex` connects only Codex; `-p core` limits the tokens to one project; `--dry-run` shows what it would do. Restart agents that are running.

   Agent tokens last 90 days. Run `dolphin connect` again to renew them: it replaces each agent's token and revokes the old one.

5. **Tell the agents to use it.** In each repository, run `dolphin connect --instructions` once. It adds a short section to `AGENTS.md` and `CLAUDE.md` telling agents to call `get_context` before a task; commit it. Without it, agents often forget to ask for context.

## Your daily workflow

**Starting a task.** Just ask your agent to do the work. Its instructions tell it to call `get_context` first. It receives the pinned documents, the approved sections that match the task, and any matching notes, all with citations. To see what it saw:

```sh
dolphin search "retry policy for webhooks" --notes
```

**You or your agent learned something.** If the rest of the team's agents should know it, share it as a note:

```sh
dolphin note "The payments sandbox rejects amounts above 10000 cents" --tags payments
```

Agents do this themselves with `add_note`. Codex and some other clients ask you to confirm first; that is expected. A note reaches every agent at once, marked unverified.

**A document is wrong or missing.** Propose a change. You can ask your agent ("propose an update to the error-handling convention that adds the 422 rule"), or do it yourself:

```sh
dolphin doc errors.md --body > errors.md   # the current text; edit the file
dolphin push errors.md --id <document-id> --rationale "Agreed in API review on 2 Dec"

dolphin push deploy.md --title "Deploying" --type runbook --tags deploy --pin   # a new document
dolphin rm <document-id> --rationale "Replaced by runbooks/deploy.md"         # a deletion
```

Nothing changes until an approver approves. Follow your proposals with `dolphin proposals --status all`, and withdraw one with `dolphin withdraw <id>`.

**A note is wrong or stale.** Dismiss it so agents stop seeing it: `dolphin dismiss <note-id> --reason "fixed in v2"`. You can dismiss your own notes; approvers can dismiss anyone's.

**Turning a good note into a document.** Propose a document from it: an agent's `propose_change` with `from_note`, or ask your agent to do it. When the proposal is approved, the note is marked promoted and agents see only the approved document.

## For approvers

Your job is to keep the approved knowledge correct. If your admin set up [chat notices](operations.md#tell-approvers-in-a-chat-channel), new proposals appear in your team's channel. Either way, check the queue regularly:

```sh
dolphin proposals                        # pending ones in your project
dolphin review <proposal-id>             # who proposed it, why, and the diff
dolphin approve <proposal-id> --note "Matches what we agreed"
dolphin reject <proposal-id> --reason "We decided against this; see decisions/0007"
```

Or review in a browser: `dolphin web` opens the hub's web page, signed in as you, with the pending proposals of every project you belong to. `dolphin web <proposal-id>` opens one proposal, with its diff and buttons to approve or reject it. When a chat notice links to the page, open the link; if you are not signed in, the page asks you to run `dolphin web`. Signing in from the page lasts 12 hours, and **Sign out** ends it. On a machine without a browser, `dolphin web --print` prints a one-time link to open elsewhere within two minutes.

Things to know:

- **You cannot approve your own proposal** unless the project allows it (for projects with a single maintainer). Another approver must review it. This includes proposals your own agents made.
- **Agents can never approve.** Approving needs your human token.
- **A rejection needs a reason.** The proposer and their agent read it.
- **Stale proposals are refused.** An update records the document version it was based on. If someone changed the document since, approval fails with a conflict instead of silently undoing their change. Ask the proposer to propose again from the current version.
- **What to approve.** Good knowledge is specific, current, and written so that an agent can act on it: "return 422 for validation errors" beats "use proper status codes". Prefer one document per topic, and pin only what every task needs.

Approving commits the change to the knowledge repository, with the proposer as author and you as committer. The full history is kept: `dolphin doc <path> --revision <commit>` shows any earlier version.

## For admins

**Add a person.**

```sh
dolphin invites add alice@acme.com --name "Alice" -p core --role contributor
```

It prints a one-time code. Send it to Alice privately, with the hub's URL and this guide; she runs `dolphin login <hub-url>` and enters it. The code works for 7 days (`--days`, at most 30). `dolphin invites` shows which codes were used, and `dolphin invites revoke <id>` stops one.

**Someone needs to log in again** (a new machine, or their token expired): `dolphin invites add alice@acme.com`. No name is needed for an existing user, and the role, if you give one, never lowers theirs.

**Create a project.** `dolphin project create web --name "Web app"`. Add `--allow-self-approval` only if one person maintains it alone. For team-wide conventions shared by all projects, create a shared project (for example `eng`) and add everyone as a reader.

**Change or remove access.** `dolphin project add-member <user-id> --role approver` changes a role; `dolphin project remove-member <user-id>` removes it.

**A laptop is lost.** `dolphin disconnect` cannot help, because it only revokes the tokens of the machine it runs on. From another machine, the owner runs `dolphin token list`, where tokens from `connect` are labelled with the machine's name and the agent, such as `alice-mbp codex`, and revokes each with `dolphin token revoke <token-id>`. Revoke the human token from that laptop too. An org admin can do the same for them: `dolphin token list --user alice@acme.com`, then `dolphin token revoke <token-id>`.

**When someone leaves.** `dolphin users disable alice@acme.com`. From that moment none of their tokens works, human or agent, web sessions included, and they cannot log in again with an invite, a sign-in link or single sign-on. Their tokens are revoked too. What they wrote, proposed and approved stays, with its history. `dolphin users` shows who is disabled; `dolphin users enable alice@acme.com` lets someone back in, with new tokens. You cannot disable yourself.

**Audit.** Every read by an agent, every proposal and every decision is in the audit log: `GET /v1/audit` with an org admin token.

## What not to put in the hub

- **No secrets.** No passwords, API keys, tokens or private keys in notes or documents. Write "the key is in Vault at `payments/sandbox`", not the key.
- **No customer data.**
- **Remember where text goes.** The hub runs on your infrastructure. But whatever it sends to an agent goes to that agent's model provider. Keep each project's members to the people and agents that need it.

## Troubleshooting

| You see | It means | Do this |
|---|---|---|
| `no hub given and dolphin is not set up on this machine` | You are not logged in to a hub, and local mode is not set up. | Run `dolphin login <hub-url>` for your team's hub, or `dolphin init` to use dolphin on your own. |
| `no token for this hub` | `DOLPHIN_URL` names a hub you have no token for. | Run `dolphin login`, or set `DOLPHIN_TOKEN`. |
| `this invite code is not valid, was already used or has expired` | The code was mistyped, used, revoked or too old. | Ask an admin for a new invite. |
| `unauthenticated` | The token is wrong, revoked or expired. | Ask an admin for an invite and run `dolphin login` again. |
| `this needs the approver role in project "core"` | Your role is too low for that. | Ask a project admin. |
| `this needs a human token; agent tokens cannot do it` | An agent tried to approve, or to issue a token. | Do it yourself with the CLI. |
| `you proposed this change; another approver must review it` | Self-approval is off. | Ask another approver. |
| `document ... has changed since that version` | Someone changed the document after you read it. | Read it again and redo the change on top. |
| `give --project or set DOLPHIN_PROJECT` | The command needs to know the project. | Pass `-p core` or export `DOLPHIN_PROJECT`. |
| `too many requests` | You hit the rate limit. | Wait a second; tell your admin if it keeps happening. |
| The agent never calls the dolphin tools | Its instructions don't mention them. | Add the `AGENTS.md` snippet from [agents.md](agents.md). |
| Codex says the tool call "requires approval" | Codex asks before tools that write. | Run Codex interactively and approve the call. |

## Command cheat sheet

```text
dolphin whoami | projects
dolphin docs [--type T] [--tag X]              dolphin doc <id|path> [--revision R] [--body]
dolphin search <words> [--notes]               dolphin push <file.md> [--id ID] ...
dolphin rm <id|path> [--rationale R]
dolphin proposals [--status S]                 dolphin review | approve | reject | withdraw <id>
dolphin web [proposal-id] [--print]
dolphin notes [--status S]                     dolphin note <text> [--tags a,b]
dolphin dismiss <note-id> [--reason R]
dolphin login [--sso] [hub-url] | logout       dolphin init
dolphin connect | disconnect [agent...]        dolphin token issue | list [--user U] | revoke
dolphin invites [add | revoke]                 dolphin users [add | disable | enable]
dolphin project create | members | add-member | remove-member
```

Every command has `--help`. Shell completion: `dolphin completion zsh` (or bash, fish, powershell).
