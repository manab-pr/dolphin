---
title: Architecture
description: How dolphin is built. Layers, ports and adapters, the two ways it runs, and how knowledge, notes and search flow.
---

## Layers

Source dependencies point inward only. `internal/archtest` fails the build if a package breaks this.

```
cmd/hub, cmd/dolphin           entry points (Cobra commands)
internal/bootstrap             composition root: config, wiring; the only place that names concrete adapters
internal/adapter/in/rest       HTTP + JSON API
internal/adapter/in/rest/dto   the REST API's request and response types; the CLI uses them too
internal/adapter/in/mcp        MCP over streamable HTTP, for agents
internal/adapter/in/mcp/dto    the MCP tools' argument types
internal/adapter/in/web        the web page for reviewing proposals: HTML from the server, no JavaScript
internal/adapter/in/review     what the REST API and the web page share, such as a proposal's diff
internal/adapter/out/...       one package per provider; they never import each other
internal/adapter/out/internal  helpers the providers share, such as vector maths
internal/app/...               use cases: access, knowledge, note, assembly, embedding
internal/eval                  search-quality measurements (tests only)
internal/app/port              the interfaces use cases need
internal/domain                entities and rules; standard library only
internal/errmsg                every message a user or agent can see; imports nothing, usable by all
migrations                     SQL schema, embedded in the binary
```

**DTOs.** Nothing outside a `dto` package is sent or received as JSON. Handlers decode a DTO, map it to a use-case input, and map the result back (`rest/mapper.go`). DTOs hold only standard-library types, with IDs as strings, so the wire format changes only when a DTO does.

**Error messages.** Every message a person or agent can see lives in `internal/errmsg`, one file per area: domain validation, access, knowledge, notes, context, HTTP, MCP, configuration and the CLIs. Code refers to the constant, for example `domain.Forbiddenf(errmsg.SelfApproval)`. The short context added when an error is passed up, as in `fmt.Errorf("read document: %w", err)`, stays next to the code it describes.

## Ports and adapters

| Port | Hub | Local mode | Contract test |
|---|---|---|---|
| `KnowledgeStore` | `gitstore`: a bare Git repository per org | `gitstore` | `porttest.RunKnowledgeStore` |
| `SearchIndex` | `postgres`: full-text search over heading-sized chunks | `sqlite`: FTS5 with the Porter stemmer | `porttest.RunRecordStore` |
| `VectorIndex` | `postgres`: pgvector, exact cosine search | `sqlite`: vectors as blobs, compared in Go | `porttest.RunRecordStore` |
| `Embedder` | `embedhttp`: any OpenAI-compatible embeddings API; optional | `embedhttp`; optional | `embedhttp`'s tests, against a fake server |
| `ProposalRepo`, `NoteStore` | `postgres` | `sqlite` | `porttest.RunRecordStore` |
| `OrgRepo`, `UserRepo`, `ProjectRepo`, `MembershipRepo`, `TokenRepo`, `InviteRepo`, `AuditLog`, `Transactor` | `postgres` | `sqlite` | `porttest.RunAccessStore` |
| `Notifier` | `webhook`: posts to a chat webhook in the background; optional | none | `webhook`'s tests, against a fake server |
| `SignInCodes` | `ephemeral`: in memory, for the two minutes a code lives | none | `access`'s tests |
| `IdentityProvider` | `oidc`: OpenID Connect, code flow with PKCE; optional | none | `oidc`'s tests, against a fake provider |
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

- **Another vector store.** Implement `VectorIndex` on a dedicated vector database, if a project outgrows exact search in PostgreSQL (hundreds of thousands of sections).
- **Hosted Git.** Implement `KnowledgeStore` on a remote, or mirror the local repositories with a push after each commit.
- **Several hub instances.** Replace `locallock` with a PostgreSQL advisory lock and move the repositories to shared storage.
- **Another embedded database.** Local mode's `sqlite` adapter shows the size of the job: about 950 lines of Go and one schema file, passing the same contracts as `postgres`.

## Knowledge flow

1. **Propose.** Contributors and agents propose a create, update or delete. Updates name the version they were based on.
2. **Review.** With a webhook configured, the hub posts a notice to the team's chat channel after the proposal is saved, and again after each decision. A notice never holds up or fails the action. A human approver reads the diff. Agent tokens cannot approve, and by default nobody approves their own proposal.
3. **Commit.** Approval checks the base version against the repository, commits with the proposer as author, the approver as committer and a `Proposal-ID` trailer, then moves `main` with a compare-and-swap.
4. **Record.** In one database transaction: the proposal is marked approved, a promoted note is marked promoted, the audit event is written, and the search index is rebuilt at the new revision.
5. **Reconcile.** At startup, every minute and before each approval, any commit whose proposal is still pending is recorded, and the index is rebuilt if it lags the repository.

## Note flow

1. **Add.** A note is stored in the database and is visible to every agent in the project at once, marked unverified.
2. **Find.** `get_context` and search find active notes of the caller's project by keyword and, with embeddings on, by meaning, as for sections below.

## Search

1. **Index.** Each approved document is split into heading-sized sections. Each section is stored with its words for full-text search, and with a key: the SHA-256 of the text that is embedded, which is the document's title, the section's heading and its text. Notes get the same key from their text.
2. **Embed (optional).** The embedding service embeds every section and active note whose key has no vector for the configured model, in batches, in the background: right after a change, and every minute. A vector is reused for as long as its text does not change, so rebuilding the index costs nothing. Vectors nothing needs any more, and those of other models, are removed. A text the API refuses, for example for its length, stays findable by keyword.
3. **Find.** A query is embedded once. Sections are ranked by words and, separately, by cosine similarity, and the two rankings are merged with reciprocal rank fusion, so a section both rankings like comes first. Matches by meaning far below the best one (under 80% of its similarity) are left out, so an unanswerable question does not fill an agent's context. If embedding the query or the vector search fails, words alone are used.
4. **Measure.** `internal/eval` holds a fixed set of documents and questions; `task eval` reports recall@5 and MRR for keywords alone and with a model.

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
