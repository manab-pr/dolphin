# Mem0: finding notes by meaning

Without Mem0, the hub finds notes by their words (PostgreSQL full-text search). A note that says "the staging DB is wiped on Sundays" does not match a task about "seed data after the weekend reset".

With Mem0 turned on, the hub keeps a copy of each active note in [Mem0](https://github.com/mem0ai/mem0), which matches by meaning. When an agent asks for context or searches notes:

1. Mem0's matches come first.
2. Keyword matches follow.
3. Duplicates are dropped.

Approved documents are not affected. They are always searched by the hub itself.

## How it works

```
note added ──► hub database (source of truth) ──sync──► Mem0 (copy, text + embedding)
                     ▲                                        │
get_context ─────────┴── check every match: same project, ◄──┘ recall
                          still active
```

**Storage:**
- The hub's database stays the source of truth. Mem0 holds only copies, under a Mem0 user id that names the project.
- Each copy carries the note's id. Every match Mem0 returns is checked against the hub's database before an agent sees it. A dismissed note, or one from another project, never leaks through.

**Sync:**
- The hub copies new notes into Mem0 straight after they are added.
- It removes dismissed and promoted notes straight after they change.
- A sync also runs every minute, which catches anything that failed.

**Failure handling:**
- If Mem0 is down, search falls back to keywords and the hub logs a warning. Nothing else breaks.
- Mem0's data can be rebuilt at any time from the hub's database, so it is not part of the backup.

**No LLM is called.** Notes are stored verbatim (`infer=false`), so Mem0 makes no LLM call. It only computes an embedding of each note and of each query.

## Where note text goes

Mem0 and its database run in your Compose stack, on your machines. The one outside call is to the **embedding endpoint**, which receives the text of every note and every search query.

- **Default:** OpenAI's API (`text-embedding-3-small`). You need an OpenAI API key, and note text goes to OpenAI.
- **Fully in your network:** point Mem0 at any OpenAI-compatible embedding server you run, such as Ollama, vLLM or Hugging Face TEI. Then no text leaves your infrastructure. See [Self-hosted embeddings](#self-hosted-embeddings).

Mem0's anonymous telemetry is turned off in the Compose file (`MEM0_TELEMETRY=false`).

## Turn it on

In `.env`:

```sh
COMPOSE_PROFILES=mem0                 # add ,tls if you also use the TLS proxy
DOLPHIN_MEM0_URL=http://mem0:8000
MEM0_API_KEY=<openssl rand -hex 32>   # the hub's key for Mem0; Mem0 is not published
MEM0_JWT_SECRET=<openssl rand -hex 32>
MEM0_OPENAI_API_KEY=sk-...            # for OpenAI embeddings
```

Then:

```sh
task up
task logs     # look for: "mem0 connected; notes are searched by meaning and keyword"
```

The first `task up` builds Mem0's server from a pinned commit of its repository, which takes a few minutes. Notes that existed before are copied in on the first sync; `task memory:sync` does it at once.

## Self-hosted embeddings

Mem0 talks to any server that implements OpenAI's `POST /v1/embeddings`.

**Ollama example:** add an `ollama` service to the Compose file, then pull an embedding model:

```sh
docker compose -f deploy/docker-compose.yml --env-file .env exec ollama ollama pull nomic-embed-text
```

and set in `.env`:

```sh
MEM0_OPENAI_BASE_URL=http://ollama:11434/v1
MEM0_OPENAI_API_KEY=ollama             # any non-empty value
MEM0_EMBEDDER_MODEL=nomic-embed-text
```

**Vector size.** Mem0 creates its vector table for 1536 dimensions, the size of OpenAI's `text-embedding-3-small`. A model with another size, such as `nomic-embed-text` (768), must be configured in Mem0 before the first note is stored. Mem0 keeps this setting in its database, so it survives restarts. The server is not published, so run the call from inside its container:

```sh
docker compose -f deploy/docker-compose.yml --env-file .env exec mem0 python -c '
import json, os, urllib.request
body = {"embedder": {"config": {"embedding_dims": 768}}, "vector_store": {"config": {"embedding_model_dims": 768}}}
req = urllib.request.Request("http://127.0.0.1:8000/configure", json.dumps(body).encode(),
    {"Content-Type": "application/json", "X-API-Key": os.environ["ADMIN_API_KEY"]})
print(urllib.request.urlopen(req).read().decode())'
```

Then run `task memory:resync`. If Mem0 already holds vectors of another size, delete its volumes first (`mem0pgdata`, `mem0history`).

## Operations

| Task | Command |
|---|---|
| Sync now | `task memory:sync` |
| Copy every active note again, for example into a new, empty Mem0 | `task memory:resync` |
| Turn it off | Empty `DOLPHIN_MEM0_URL`, remove `mem0` from `COMPOSE_PROFILES`, `task up`. The copies in Mem0 stay until you delete its volumes (`mem0pgdata`, `mem0history`). |
| Mem0's data was lost | `task memory:resync` |

`resync` does not delete copies already in the old Mem0. Use it with an empty Mem0, or clear the old one first; otherwise each note has two copies there. Agents still see each note only once.

## Settings

| Variable | Where | Meaning |
|---|---|---|
| `DOLPHIN_MEM0_URL` | hub | Mem0's address; empty turns Mem0 off |
| `DOLPHIN_MEM0_API_KEY` | hub | Sent as `X-API-Key`. In Compose it is set from `MEM0_API_KEY`. |
| `MEM0_API_KEY` | Compose | Mem0's admin key, shared with the hub |
| `MEM0_JWT_SECRET` | Compose | Required by Mem0's server |
| `MEM0_OPENAI_API_KEY` | Compose | Key for the embedding endpoint |
| `MEM0_OPENAI_BASE_URL` | Compose | Embedding endpoint; empty means OpenAI |
| `MEM0_EMBEDDER_MODEL` | Compose | Embedding model; default `text-embedding-3-small` |

## Replacing Mem0

Mem0 is one adapter behind the `NoteMemory` port (`internal/app/port`). Another semantic store can take its place, for example pgvector in the hub's own database:

1. Implement the three methods: `Remember`, `Forget` and `Recall`.
2. Pass `porttest.RunNoteMemory`.
3. Wire it in `internal/bootstrap`.

See [architecture.md](architecture.md).
