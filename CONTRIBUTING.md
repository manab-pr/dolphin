# Contributing to dolphin

Thank you for helping. This guide says how to report a problem, ask for a
feature, and send a change, so that every issue and pull request lands in
the right place and can be answered quickly.

By contributing, you agree that your contribution is licensed under the
[MIT license](LICENSE), like the rest of dolphin.

## Contents

- [Report a security problem](#report-a-security-problem)
- [Open an issue](#open-an-issue)
- [Send a pull request](#send-a-pull-request)
- [Set up and test](#set-up-and-test)
- [Rules the code follows](#rules-the-code-follows)
- [How issues and pull requests are handled](#how-issues-and-pull-requests-are-handled)

## Report a security problem

**Never in a public issue.** Report it privately through
[GitHub's private vulnerability reporting](https://github.com/manab-pr/dolphin/security/advisories/new).
See [SECURITY.md](SECURITY.md).

## Open an issue

[Open an issue](https://github.com/manab-pr/dolphin/issues/new/choose) and
pick the form that fits. Each form adds a label, so the issue is sorted
from the start:

| Form | For | Label |
|---|---|---|
| Bug report | Something works differently than documented, fails or crashes | `bug` |
| Feature request | Something dolphin does not do yet, or should do differently | `enhancement` |
| Documentation | A page that is wrong, unclear or missing | `documentation` |
| Question | How to do something, after reading the [documentation](https://manab-pr.github.io/dolphin/) | `question` |

Blank issues are turned off, so that every issue has what is needed to act
on it. Before you open one:

- **Search** [the existing issues](https://github.com/manab-pr/dolphin/issues?q=is%3Aissue),
  open and closed. If yours is there, add what is new to it, or a 👍.
- **One problem per issue.** Two bugs are two issues.
- **Remove secrets.** Tokens (`dph_…`), invite and sign-in codes, passwords,
  database URLs and internal host names do not belong in an issue. Logs
  and command output often contain them.
- **Say which version.** `dolphin --version` for the CLI; for a hub, the
  image tag, or `hub version`.

## Send a pull request

1. **Agree on larger changes first.** For a new feature, a new command, a
   change to the REST API, MCP tools, configuration or database schema, or
   anything that changes behaviour people rely on, open an issue first and
   wait for a reply. Small fixes, tests and documentation can go straight
   to a pull request.
2. **Fork the repository and branch from `main`.** Name the branch after
   the change: `fix/…`, `feat/…`, `docs/…` or `chore/…`.
3. **Make one change per pull request.** A fix and an unrelated clean-up
   are two pull requests; they are easier to review and to revert.
4. **Add tests** for what you change. A bug fix comes with a test that
   fails without it.
5. **Update the documentation** in `site/` when behaviour, a command, a
   setting or the API changes.
6. **Run `task check`** and make sure it passes (see below).
7. **Open the pull request against `main`** and fill in the template: pick
   its type, link the issue (`Fixes #123`), and say how you tested it.

### Commits

- Write the subject in the imperative, as a sentence of at most about 70
  characters: `Refuse control characters in note text`, not
  `fixed stuff` or `feat: notes`.
- In the body, say **why**, and anything a reviewer would not see from the
  diff.
- Keep commits that do one thing. You do not need to squash them; the
  maintainer may squash when merging.

### What makes a pull request easy to accept

- It does what its issue agreed, and no more.
- `task check` passes, and CI is green.
- New behaviour has tests; the tests say what they check in their names.
- Messages people or agents see are clear, complete sentences, in
  `internal/errmsg`.
- The documentation and the generated CLI reference are up to date.
- Nothing breaks existing hubs, tokens or data without a migration and a
  note in the pull request.

## Set up and test

You need Go 1.27.4 or newer, [Task](https://taskfile.dev),
[golangci-lint](https://golangci-lint.run) 2.15 or newer, and Docker for
the tests that use PostgreSQL. For the Helm chart, also
[Helm](https://helm.sh).

```sh
git clone https://github.com/<you>/dolphin && cd dolphin
task build      # bin/hub and bin/dolphin
```

| Task | Does |
|---|---|
| `task test` | Every test that needs no Docker; PostgreSQL tests are skipped unless `DOLPHIN_TEST_DATABASE_URL` is set |
| `task test:db` | Every test, against a throwaway PostgreSQL with pgvector in Docker |
| `task lint` | The linters |
| `task lint:helm` | Lint the Helm chart |
| `task check` | What CI runs: lint, then `task test:db` |
| `task eval` | Search quality on a fixed set of questions |

Tests never touch your real `~/.dolphin` or your agents' settings: they run
with a temporary home. Tests that use PostgreSQL create and drop their own
databases on the server you point them at; do not point them at a database
you care about.

After changing a `dolphin` command, regenerate the CLI reference, or
`task check` fails:

```sh
go test ./cmd/dolphin -run TestCLIReference -update-docs
```

The documentation site is in `site/`:

```sh
cd site && npm ci && npm run dev    # http://localhost:4321/dolphin/
```

## Rules the code follows

The [architecture page](https://manab-pr.github.io/dolphin/project/architecture/)
explains these in full.

- **Dependencies point inward.** Domain, then use cases, then adapters.
  `internal/archtest` fails the build if a package breaks this. Outbound
  adapters never import each other.
- **Ports have contract tests.** A storage port's behaviour is tested once
  in `internal/app/port/porttest`, and every adapter (memory, SQLite,
  PostgreSQL) runs the same suite. A new method gets a contract test.
- **Every message a person or agent sees lives in `internal/errmsg`.**
- **Nothing outside a `dto` package is sent or received as JSON.**
- **Security-sensitive changes are audited.** A use case that allows or
  refuses something records it in the audit log, as its neighbours do.
- **Modern Go.** Use current idioms (`errors.AsType`, `t.Context()`,
  `omitzero`, `encoding/json/v2`, `new(value)`).
- **New dependencies need a reason.** Say in the pull request why the
  standard library or an existing dependency is not enough.

## How issues and pull requests are handled

**Issues.** A new issue starts with its type label and `triage`. When the
maintainer has looked at it, `triage` is removed and the issue is either:

- accepted, and may get `help wanted` or `good first issue`;
- answered or fixed;
- closed as `duplicate`, `invalid` (not a dolphin problem, or not enough
  to act on) or `wontfix` (out of scope), with a reason.

An issue waiting on its author for more information may be closed after
about two weeks without a reply; it can be reopened at any time.

**Pull requests.** Every pull request needs green CI and approval by the
code owner before it is merged into `main`. Pull requests from first-time
contributors need a maintainer to start CI. The maintainer may ask for
changes, push small fixes to your branch, or squash commits when merging.
A pull request without an agreed issue that changes behaviour may be
closed with a request to discuss it first.

**Releases.** Merged changes are released with the next version tag. See
[Releases](https://manab-pr.github.io/dolphin/project/releases/).
