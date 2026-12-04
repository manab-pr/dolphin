# Connecting AI agents

Every developer's agent connects to the same hub over MCP. The hub is the shared state: what one agent learns, the others see on their next call.

## The quick way: `dolphin connect`

**On your own**, after `dolphin init` and without `DOLPHIN_URL`, `dolphin connect` adds a command, `dolphin mcp --agent <name>`, to each agent. The agent starts it over standard input and output; there is no URL and no token to handle. See [local mode](user-guide.md#on-your-own-local-mode).

**With a team hub**, log in first with `dolphin login <hub-url>` (or set `DOLPHIN_URL` and your human `DOLPHIN_TOKEN`):

```sh
dolphin connect                  # every supported agent found on this machine
dolphin connect claude codex     # only these
dolphin connect -p core          # tokens limited to project core
dolphin connect --dry-run        # show what would change
dolphin connect --instructions   # also add the instructions to AGENTS.md and CLAUDE.md in this directory
```

For each agent, `connect`:

1. issues an agent token labelled with this machine and the agent, such as `alice-mbp codex`;
2. adds a server named `dolphin` to the agent's **user-level** settings:

   | Agent | Written with | Where |
   |---|---|---|
   | Claude Code | `claude mcp add --scope user` | `~/.claude.json` |
   | Codex | `[mcp_servers.dolphin]` table, checked with `codex mcp get` | `~/.codex/config.toml` (or `$CODEX_HOME`) |
   | Cursor | `mcpServers.dolphin`, other entries kept | `~/.cursor/mcp.json` |
   | Antigravity | `agy mcp add` | the `agy` CLI's and editor's settings |

3. revokes the token the previous `connect` issued for that agent on this machine.

If an agent cannot be configured, its new token is revoked and its settings are left as they were; the other agents are still connected.

The token is written only into settings in your home directory, never into a repository. Files that `connect` writes itself are readable only by you (mode 0600). Claude Code and Antigravity receive the token as a command-line argument, as their own `mcp add` commands require.

Run `connect` again to renew tokens before they expire (90 days by default; `--days`). `dolphin disconnect` removes the server from the agents and revokes their tokens. `--name` uses another server name, for example to connect to the hubs of two orgs.

The rest of this page does the same by hand.

## 1. Get an agent token

Each developer needs an **agent** token of their own, so the audit log shows whose agent did what. Agent tokens can read, add notes and propose changes. They can never approve.

```sh
dolphin login https://hub.example.internal    # once, with an invite code
dolphin token issue --kind agent --label "alice laptop claude-code" --project core --days 90
```

Keep the printed `dph_...` secret in your shell profile or password manager as `DOLPHIN_TOKEN_AGENT`. Do not commit it.

Limiting the token to one project (`--project`) means the agent never needs to name the project.

## 2. Add the server to your agent

The endpoint is `<DOLPHIN_URL>/mcp` (streamable HTTP, bearer token).

### Claude Code

For one developer:

```sh
claude mcp add --transport http dolphin https://hub.example.internal/mcp \
  --header "Authorization: Bearer $DOLPHIN_TOKEN_AGENT"
```

For the whole team, commit `.mcp.json` at the repository root; each developer sets `DOLPHIN_TOKEN_AGENT` in their environment:

```json
{
  "mcpServers": {
    "dolphin": {
      "type": "http",
      "url": "https://hub.example.internal/mcp",
      "headers": { "Authorization": "Bearer ${DOLPHIN_TOKEN_AGENT}" }
    }
  }
}
```

### Codex

In `~/.codex/config.toml`, or `.codex/config.toml` in a trusted project:

```toml
[mcp_servers.dolphin]
url = "https://hub.example.internal/mcp"
bearer_token_env_var = "DOLPHIN_TOKEN_AGENT"
```

Or: `codex mcp add dolphin --url https://hub.example.internal/mcp --bearer-token-env-var DOLPHIN_TOKEN_AGENT`.

`DOLPHIN_TOKEN_AGENT` must be set in the environment Codex starts in. The read tools are marked read-only, so Codex runs them without asking. It asks you before `add_note` and `propose_change`; in `codex exec`, where it cannot ask, those two calls are refused.

### Cursor

In `.cursor/mcp.json` (project) or `~/.cursor/mcp.json` (global):

```json
{
  "mcpServers": {
    "dolphin": {
      "url": "https://hub.example.internal/mcp",
      "headers": { "Authorization": "Bearer ${env:DOLPHIN_TOKEN_AGENT}" }
    }
  }
}
```

Set `DOLPHIN_TOKEN_AGENT` where Cursor can see it (your shell profile, then restart Cursor).

### Antigravity

```sh
agy mcp add --header "Authorization: Bearer $DOLPHIN_TOKEN_AGENT" dolphin https://hub.example.internal/mcp
```

This writes the server to the configuration of both the `agy` CLI and the Antigravity editor. `agy` asks before it runs an MCP tool; in print mode (`agy -p`), where it cannot ask, add an allow rule for the `dolphin` server in its settings, or run it interactively.

### Custom agents

Any MCP client with streamable HTTP works. Send `Authorization: Bearer <token>` on every request. The hub runs stateless, so there is no session to keep.

## 3. Tell the agent to use it

Tools are only useful if the agent calls them at the right time. `dolphin connect --instructions` adds this to `AGENTS.md` and `CLAUDE.md` in the current directory, between `<!-- dolphin:begin -->` and `<!-- dolphin:end -->` markers so that a second run updates it in place. Or add it by hand to `CLAUDE.md`, `AGENTS.md` or a Cursor rule:

```markdown
## Shared engineering context (dolphin MCP server)

- Before starting any task, call `get_context` with a one-sentence description of the task. Follow the approved documents it returns; cite them by their citation when you rely on them.
- Approved documents are canonical. Notes are unverified: check them before relying on them. If they conflict, approved documents win.
- When you learn something other developers' agents should know (a gotcha, a fact about a system, a decision made in this conversation), call `add_note` with one short, self-contained fact.
- When an approved document is wrong or missing, call `propose_change`. For an update, read the document with `get_document` first and pass its `version` as `base_version`. Tell the user that a human must approve it.
- Never put secrets, credentials or customer data in notes or proposals.
```

## Tools

| Tool | Role needed | What it does |
|---|---|---|
| `get_context` | reader | Pinned documents, best-matching approved sections, then matching notes, within a size budget |
| `search_context` | reader | Searches approved documents, and optionally notes |
| `get_document` | reader | One document by id or path, optionally at an older revision |
| `list_documents` | reader | Documents by type or tag |
| `list_projects` | reader | Projects the token can use |
| `list_proposals` | reader | Proposals and their review status |
| `add_note` | contributor | Shares an unverified fact at once |
| `propose_change` | contributor | Proposes creating, updating or deleting a document |

Approval is deliberately absent. A human approves with `dolphin approve` or the REST API, using a human token.

## Keep in mind

Whatever the hub returns goes into the agent's model, which for Claude Code, Codex and Cursor runs at that vendor. Only give agents access to projects whose content may leave your infrastructure that way.

With [search by meaning](operations.md#search-by-meaning) on, the text of every document, note and search also goes to the configured embeddings API: OpenAI, or a server you run.
