# Architecture

## Layers

Source dependencies point inward only. `internal/archtest` fails the build if a package breaks this.

```
cmd/hub, cmd/dolphin           entry points (Cobra commands)
internal/bootstrap             composition root: config, wiring; the only place that names concrete adapters
internal/adapter/in/rest       HTTP + JSON API
internal/adapter/in/rest/dto   the REST API's request and response types; the CLI uses them too
internal/adapter/in/mcp        MCP over streamable HTTP, for agents
internal/adapter/in/mcp/dto    the MCP tools' argument types
internal/adapter/out/...       one package per provider; they never import each other
internal/app/...               use cases: access, knowledge, note, assembly
internal/app/port              the interfaces use cases need
internal/domain                entities and rules; standard library only
internal/errmsg                every message a user or agent can see; imports nothing, usable by all
migrations                     SQL schema, embedded in the binary
```

**DTOs.** Nothing outside a `dto` package is sent or received as JSON. Handlers decode a DTO, map it to a use-case input, and map the result back (`rest/mapper.go`). DTOs hold only standard-library types, with IDs as strings, so the wire format changes only when a DTO does.

**Error messages.** Every message a person or agent can see lives in `internal/errmsg`, one file per area: domain validation, access, knowledge, notes, context, HTTP, MCP, memory, configuration and the CLIs. Code refers to the constant, for example `domain.Forbiddenf(errmsg.SelfApproval)`. The short context added when an error is passed up, as in `fmt.Errorf("read document: %w", err)`, stays next to the code it describes.

## Ports and adapters

| Port | Hub | Local mode | Contract test |
|---|---|---|---|
| `KnowledgeStore` | `gitstore`: a bare Git repository per org | `gitstore` | `porttest.RunKnowledgeStore` |
| `SearchIndex` | `postgres`: full-text search over heading-sized chunks | `sqlite`: FTS5 with the Porter stemmer | `porttest.RunRecordStore` |
| `ProposalRepo`, `NoteStore` | `postgres` | `sqlite` | `porttest.RunRecordStore` |
| `OrgRepo`, `UserRepo`, `ProjectRepo`, `MembershipRepo`, `TokenRepo`, `AuditLog`, `Transactor` | `postgres` | `sqlite` | `porttest.RunAccessStore` |
| `NoteMemory` | `mem0`: a self-hosted Mem0 server; optional | off | `porttest.RunNoteMemory`, against a fake server and, when configured, a real one |
| `Locker` | `locallock`: in process | `filelock`: lock files, across processes | each adapter's tests |
| all storage ports | `memory`: for use-case tests | | same contracts |

## Two ways to run

`internal/bootstrap` builds the same use cases from two sets of adapters:

- **`bootstrap.New`, the hub:** PostgreSQL, one long-running process serving REST and MCP over HTTP to a team.
- **`bootstrap.OpenLocal`, local mode:** SQLite and a Git repository in one directory (`~/.dolphin`), for one person. There is no server. Each agent starts `dolphin mcp`, which serves MCP over standard input and output. The `dolphin` CLI runs the REST handlers in-process. So several processes share one store:
  - **Database:** SQLite runs in WAL mode, and each transaction takes the write lock when it begins (`BEGIN IMMEDIATE`). It waits up to 10 s for another process.
  - **Knowledge writes:** commits to Git are serialised by `filelock`, which works across processes. The operating system releases a lock when its process exits.
  - **Start-up:** opening and migrating the database is serialised too, because agents often start at the same moment.
  - **Index:** every process reconciles the search index with the Git history when it opens the store. A long-running `dolphin mcp` also reconciles every minute.

  Local mode creates one org, one person (an org admin) and one project, `default`, where the person may approve their own proposals. Each agent gets its own agent token, kept in `credentials.json` (mode 0600), so the audit log still shows which agent did what, and agents still cannot approve.

## Replacing a provider

1. Write a new package under `internal/adapter/out/` that implements the port.
2. Run the port's contract suite against it from that package's tests.
3. Change `internal/bootstrap` to construct it. Nothing else changes.

Examples of planned swaps:

- **Semantic search.** Add an `Embedder` port and a `pgvector` (or other) `SearchIndex` that ranks by vectors and keywords. The use cases already call `SearchChunks`.
- **Another semantic store.** Implement `NoteMemory` on pgvector or another vector database, in place of Mem0.
- **Hosted Git.** Implement `KnowledgeStore` on a remote, or mirror the local repositories with a push after each commit.
- **Several hub instances.** Replace `locallock` with a PostgreSQL advisory lock and move the repositories to shared storage.
- **Another embedded database.** Local mode's `sqlite` adapter shows the size of the job: about 950 lines of Go and one schema file, passing the same contracts as `postgres`.

## Knowledge flow

1. **Propose.** Contributors and agents propose a create, update or delete. Updates name the version they were based on.
2. **Review.** A human approver reads the diff. Agent tokens cannot approve, and by default nobody approves their own proposal.
3. **Commit.** Approval checks the base version against the repository, commits with the proposer as author, the approver as committer and a `Proposal-ID` trailer, then moves `main` with a compare-and-swap.
4. **Record.** In one database transaction: the proposal is marked approved, a promoted note is marked promoted, the audit event is written, and the search index is rebuilt at the new revision.
5. **Reconcile.** At startup, every minute and before each approval, any commit whose proposal is still pending is recorded, and the index is rebuilt if it lags the repository.

## Note flow

1. **Add.** A note is stored in the database and is visible to every agent in the project at once, marked unverified.
2. **Copy (with Mem0).** The note service copies active notes into `NoteMemory` and removes notes that were dismissed or promoted. It runs right after a note changes and every minute; each note records the reference of its copy, so a failed run is finished by the next.
3. **Find.** `get_context` and search take `NoteMemory`'s matches first, then keyword matches from the database. Every match is checked against the database, so only active notes of the caller's project are shown. If `NoteMemory` fails, keyword matches alone are used.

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
