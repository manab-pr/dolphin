# dolphin

A self-hosted context hub that keeps every developer's AI agents in sync: shared, governed, versioned engineering context that Claude Code, Codex, Cursor or any MCP client can use.

- **Approved knowledge** (architecture, decisions, conventions, runbooks) lives in Git. Every change is a proposal that a human approves, so history, diff and revert come for free.
- **Notes** are unverified facts that agents share at once. A human can promote one into approved knowledge.
- **Context assembly** gives an agent the pinned documents, the best-matching approved sections and the relevant notes for its task, with citations, within a size budget.
- **Access control and audit**: org, project and role permissions, separate agent and human tokens, and an audit log of every change and every read.

Everything runs on your infrastructure: one Go binary and PostgreSQL. No model is needed.

## Quick start

```sh
cp .env.example .env    # set POSTGRES_PASSWORD
make up
make bootstrap ORG=acme ORG_NAME="Acme" EMAIL=you@acme.com NAME="You"
```

Then:

- [Connect your agents](docs/agents.md)
- [Run, onboard, review, back up](docs/operations.md)
- [Architecture and how to replace a provider](docs/architecture.md)

## Development

```sh
make build      # bin/hub and bin/dolphin
make lint
DOLPHIN_TEST_DATABASE_URL=postgres://user:pass@localhost:5432/postgres?sslmode=disable make test
```

Tests that need PostgreSQL are skipped when `DOLPHIN_TEST_DATABASE_URL` is unset. They create and drop their own databases on that server.
