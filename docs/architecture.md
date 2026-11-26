# Architecture

## Layers

Source dependencies point inward only. `internal/archtest` fails the build if a package breaks this.

```
cmd/hub, cmd/dolphin        entry points
internal/bootstrap          composition root: config, wiring; the only place that names concrete adapters
internal/adapter/in/rest    HTTP + JSON API
internal/adapter/in/mcp     MCP over streamable HTTP, for agents
internal/adapter/out/...    one package per provider; they never import each other
internal/app/...            use cases: access, knowledge, note, assembly
internal/app/port           the interfaces use cases need
internal/domain             entities and rules; standard library only
migrations                  SQL schema, embedded in the binary
```

## Ports and adapters

| Port | Adapter today | Contract test |
|---|---|---|
| `KnowledgeStore` | `gitstore`: a bare Git repository per org | `porttest.RunKnowledgeStore` |
| `SearchIndex` | `postgres`: full-text search over heading-sized chunks | `porttest.RunRecordStore` |
| `ProposalRepo`, `NoteStore` | `postgres` | `porttest.RunRecordStore` |
| `OrgRepo`, `UserRepo`, `ProjectRepo`, `MembershipRepo`, `TokenRepo`, `AuditLog`, `Transactor` | `postgres` | `porttest.RunAccessStore` |
| `Locker` | `locallock`: in process | `locallock` tests |
| all storage ports | `memory`: for use-case tests | same contracts |

## Replacing a provider

1. Write a new package under `internal/adapter/out/` that implements the port.
2. Run the port's contract suite against it from that package's tests.
3. Change `internal/bootstrap` to construct it. Nothing else changes.

Examples of planned swaps:

- **Semantic search.** Add an `Embedder` port and a `pgvector` (or other) `SearchIndex` that ranks by vectors and keywords. The use cases already call `SearchChunks`.
- **Mem0 for notes.** Implement `NoteStore` on Mem0, keeping status and scope in the hub's database.
- **Hosted Git.** Implement `KnowledgeStore` on a remote, or mirror the local repositories with a push after each commit.
- **Several hub instances.** Replace `locallock` with a PostgreSQL advisory lock and move the repositories to shared storage.

## Knowledge flow

1. **Propose.** Contributors and agents propose a create, update or delete. Updates name the version they were based on.
2. **Review.** A human approver reads the diff. Agent tokens cannot approve, and by default nobody approves their own proposal.
3. **Commit.** Approval checks the base version against the repository, commits with the proposer as author, the approver as committer and a `Proposal-ID` trailer, then moves `main` with a compare-and-swap.
4. **Record.** In one database transaction: the proposal is marked approved, a promoted note is marked promoted, the audit event is written, and the search index is rebuilt at the new revision.
5. **Reconcile.** At startup, every minute and before each approval, any commit whose proposal is still pending is recorded, and the index is rebuilt if it lags the repository.

## Repository format

```
projects/<project>/<path>.md
```

```markdown
---
id: 01a2162d-48b7-7a66-9a7d-c711e3e3b13a
title: Error handling
type: convention
owner: dev@acme.test
tags: [errors, go]
pinned: true
---

# Error handling
...
```

Document IDs never change, so moves keep history and citations. A citation is `projects/<project>/<path>@<commit>`.
