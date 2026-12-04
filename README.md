# dolphin

A self-hosted context hub that keeps every developer's AI agents in sync: shared, governed, versioned engineering context that Claude Code, Codex, Cursor or any MCP client can use.

- **Approved knowledge** (architecture, decisions, conventions, runbooks) lives in Git. Every change is a proposal that a human approves, so history, diff and revert come for free.
- **Notes** are unverified facts that agents share at once. A human can promote one into approved knowledge.
- **Context assembly** gives an agent the pinned documents, the best-matching approved sections and the relevant notes for its task, with citations, within a size budget.
- **Access control and audit**: org, project and role permissions, separate agent and human tokens, and an audit log of every change and every read.

Everything runs on your infrastructure: for a team, one Go binary and PostgreSQL; for one person, the `dolphin` binary alone. No model is needed. Optionally, [Mem0](docs/mem0.md) lets agents find notes by meaning.

## On your own

For one person whose agents should share what they learn, with no server:

```sh
curl -fsSL https://raw.githubusercontent.com/manab-pr/dolphin/main/install.sh | sh
dolphin init       # sets up ~/.dolphin
dolphin connect    # adds it to Claude Code, Codex, Cursor and Antigravity
```

Your agents now share approved knowledge and notes on this machine. They propose changes; you approve them with `dolphin proposals` and `dolphin approve`. See [the user guide](docs/user-guide.md#on-your-own-local-mode).

## For a team

Needs Docker and [Task](https://taskfile.dev).

```sh
cp .env.example .env    # set POSTGRES_PASSWORD
task up
task bootstrap ORG=acme ORG_NAME="Acme" EMAIL=you@acme.com NAME="You"
```

On each developer's machine:

```sh
curl -fsSL https://raw.githubusercontent.com/manab-pr/dolphin/main/install.sh | sh
export DOLPHIN_URL=https://hub.example.internal DOLPHIN_TOKEN=dph_...   # their human token
dolphin connect    # adds the hub to Claude Code, Codex, Cursor and Antigravity
```

Then:

- [User guide: how developers, approvers and admins use it](docs/user-guide.md)
- [Connect your agents](docs/agents.md)
- [Run, onboard, review, back up](docs/operations.md)
- [Mem0: find notes by meaning](docs/mem0.md)
- [Architecture and how to replace a provider](docs/architecture.md)

## Development

```sh
task build      # bin/hub and bin/dolphin
task lint
task test:db    # every test, against a throwaway PostgreSQL in Docker
task check      # what CI runs
task release:snapshot   # every release archive into dist/, without publishing
```

Pushing a tag `v*` makes a release: binaries for macOS, Linux and Windows on GitHub Releases, which `install.sh` downloads. With the `HOMEBREW_TAP_TOKEN` secret set, it also publishes a Homebrew cask to `manab-pr/homebrew-tap`.

`task test` runs without Docker; tests that need PostgreSQL are then skipped unless `DOLPHIN_TEST_DATABASE_URL` is set. They create and drop their own databases on that server. The Mem0 adapter's contract also runs against a real Mem0 server when `DOLPHIN_TEST_MEM0_URL` and `DOLPHIN_TEST_MEM0_API_KEY` are set.
