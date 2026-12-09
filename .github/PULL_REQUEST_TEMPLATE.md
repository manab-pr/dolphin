<!--
Thanks for the pull request. Please read CONTRIBUTING.md first.
A larger change (a feature, a new command, an API, configuration or schema
change) needs an agreed issue before it can be merged.
-->

## Type

<!-- Tick one, so the pull request can be labelled and reviewed as that kind of change. -->

- [ ] Bug fix: fixes something that worked differently than documented
- [ ] Feature: adds or changes behaviour
- [ ] Security: fixes a vulnerability or hardens something (report vulnerabilities privately first)
- [ ] Documentation only
- [ ] Refactor or tests: no change in behaviour
- [ ] Build, CI, deployment or dependencies

## Issue

<!-- "Fixes #123" closes the issue when this is merged. "Part of #123" does not. -->

Fixes #

## What and why

<!-- What changes, and why it is needed. Anything a reviewer would not see in the diff. -->

## How it was tested

<!-- The tests you added, and what you ran by hand. -->

## Breaking changes

<!-- Does this change anything existing hubs, CLIs, agents, tokens, configuration or data rely on?
     If so, what breaks and what people must do. Otherwise write "None". -->

None

## Checklist

- [ ] `task check` passes (lint, and every test against PostgreSQL)
- [ ] New behaviour has tests; a bug fix has a test that fails without it
- [ ] Messages people or agents see are in `internal/errmsg`
- [ ] The documentation in `site/` is updated, and the CLI reference regenerated if a command changed
- [ ] No secrets, tokens or personal data in the code, tests or this description
