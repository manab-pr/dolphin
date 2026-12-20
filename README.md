# dolphin

**Documentation: [manab-pr.github.io/dolphin](https://manab-pr.github.io/dolphin/)**

A self-hosted context hub that keeps every developer's AI agents in sync: shared, governed, versioned engineering context that Claude Code, Codex, Cursor or any MCP client can use.

<p align="center">
  <img src="docs/images/proposal.png" alt="A proposal from an agent to change a document, with its reason, its diff and the Approve and Reject buttons" width="820">
</p>
<p align="center">An agent proposes a change; a person reads the diff and approves or rejects it.</p>

- **Approved knowledge** (architecture, decisions, conventions, runbooks) lives in Git. Every change is a proposal that a human approves, so history, diff and revert come for free.
- **Notes** are unverified facts that agents share at once. A human can promote one into approved knowledge.
- **Context assembly** gives an agent the pinned documents, the best-matching approved sections and the relevant notes for its task, with citations, within a size budget.
- **Access control and audit**: org, project and role permissions, separate agent and human tokens, and an audit log of every change and every read.

<table>
  <tr>
    <td width="50%"><img src="docs/images/documents.png" alt="A project's approved documents, grouped by type, with the pinned ones marked"></td>
    <td width="50%"><img src="docs/images/notes.png" alt="Notes that agents shared, each with links to make it a document or dismiss it"></td>
  </tr>
  <tr>
    <td align="center">Approved documents; agents get the pinned ones at the start of a task</td>
    <td align="center">Notes from agents, unverified until someone makes one a document</td>
  </tr>
</table>

Everything runs on your infrastructure: for a team, one Go binary and PostgreSQL; for one person, the `dolphin` binary alone. No model is needed. Optionally, an embedding model (a local one such as Ollama, or OpenAI) lets agents find knowledge by meaning as well as by words.

## On your own

For one person whose agents should share what they learn, with no server:

```sh
curl -fsSL https://raw.githubusercontent.com/manab-pr/dolphin/main/install.sh | sh
dolphin init       # sets up ~/.dolphin
dolphin connect    # adds it to Claude Code, Codex, Cursor and Antigravity
```

With Homebrew, `brew install --cask manab-pr/tap/dolphin` installs the same `dolphin`.

Your agents now share approved knowledge and notes on this machine. They propose changes; you approve them with `dolphin proposals` and `dolphin approve`. See [Local mode](https://manab-pr.github.io/dolphin/guides/local-mode/).

## For a team

On a server with Docker:

```sh
curl -fsSL https://raw.githubusercontent.com/manab-pr/dolphin/main/install.sh | sh
dolphin hub init --domain hub.acme.com --acme-email ops@acme.com
```

On Kubernetes, including Amazon EKS, use the Helm chart in `deploy/helm/dolphin`; see [Deploy on Kubernetes](https://manab-pr.github.io/dolphin/hub/kubernetes/). Or deploy it on Render with the Blueprint in `render.yaml`; see [Deploy on Render](https://manab-pr.github.io/dolphin/hub/render/).

`hub init` asks for your org and the first admin, writes a deployment directory with generated secrets, pulls the published images, starts PostgreSQL, the hub and HTTPS, and prints the admin's token. See [Self-host with hub init](https://manab-pr.github.io/dolphin/hub/self-host/).

The admin invites each developer, which prints a one-time code to send them:

```sh
dolphin invites add alice@acme.com --name "Alice" -p core
```

On each developer's machine:

```sh
curl -fsSL https://raw.githubusercontent.com/manab-pr/dolphin/main/install.sh | sh
dolphin login https://hub.acme.com    # asks for the invite code
dolphin connect                       # adds the hub to Claude Code, Codex, Cursor and Antigravity
```

Approvers review proposals with `dolphin review`, or in a browser with `dolphin web`. With your company's single sign-on (OpenID Connect) set up, people log in with `dolphin login --sso` instead of an invite code.

Then:

- [Daily workflow](https://manab-pr.github.io/dolphin/guides/workflow/), [reviewing proposals](https://manab-pr.github.io/dolphin/guides/review/) and [managing people](https://manab-pr.github.io/dolphin/guides/admin/)
- [Connect your agents](https://manab-pr.github.io/dolphin/agents/connect/)
- [Run a hub](https://manab-pr.github.io/dolphin/hub/overview/): self-hosting, Kubernetes, Render, single sign-on, notifications, backups
- Reference: [CLI](https://manab-pr.github.io/dolphin/reference/cli/), [configuration](https://manab-pr.github.io/dolphin/reference/configuration/), [MCP tools](https://manab-pr.github.io/dolphin/reference/mcp/), [REST API](https://manab-pr.github.io/dolphin/reference/rest-api/)
- [Architecture](https://manab-pr.github.io/dolphin/project/architecture/) and [contributing](https://manab-pr.github.io/dolphin/project/contributing/)

## Development

To report a bug, ask for a feature or send a pull request, see [CONTRIBUTING.md](CONTRIBUTING.md). Report security problems privately, as [SECURITY.md](SECURITY.md) says.

```sh
task build      # bin/hub and bin/dolphin
task lint
task test:db    # every test, against a throwaway PostgreSQL in Docker
task check      # what CI runs
task eval       # search quality on a fixed set of questions
task release:snapshot   # every release archive into dist/, without publishing
```

Pushing a tag `v*` makes a release:

- binaries for macOS, Linux and Windows on GitHub Releases, which `install.sh` downloads;
- the images `ghcr.io/manab-pr/dolphin` (tagged `0.3.0`, `0.3` and `latest`), for amd64 and arm64, which `dolphin hub init` deploys. GitHub creates packages as private: make it public once, after the first release;
- with the `HOMEBREW_TAP_TOKEN` secret set, a Homebrew cask in `manab-pr/homebrew-tap`.

`task up` builds the images from source (`deploy/docker-compose.build.yml`); deployments pull the published ones (`deploy/docker-compose.yml`).

The documentation site is in `site/` ([Starlight](https://starlight.astro.build)): `cd site && npm ci && npm run dev`. It is published to GitHub Pages on every push to `main`. The CLI reference is generated: after changing a command, run `go test ./cmd/dolphin -run TestCLIReference -update-docs`.

`task test` runs without Docker; tests that need PostgreSQL are then skipped unless `DOLPHIN_TEST_DATABASE_URL` is set. They create and drop their own databases on that server.

## License

[MIT](LICENSE)
