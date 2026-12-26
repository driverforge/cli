# The plan file

`.agent/plan.md` is how the work survives a new session. Keep it short and
current: it records where the work is and why, not a log of everything done.
Commit it with the work.

```markdown
# <Driver name>

Device or service: <what it is, and links to its docs>
Proxies: <from .driverforge/config.json, or "none">
Supported OS: <from .driverforge/config.json>
Dev controller: <its name>

## Gates

| # | Stage | Status | Evidence |
|---|-------|--------|----------|
| 1 | Spec | passed | 24 items, 3 assumed |
| 2 | Mock | passed | mock/ answers all 24; faults: auth_expired, offline |
| 3 | Scaffold | passed | build, busted, doctor green |
| 4 | Build against Harness | failed (2) | validate: api_requires_newer_os in lib/http.lua:41 |
| 5 | Dev controller | not started | |
| 6 | Real device | not started | |
| 7 | Docs and package | not started | |
| 8 | Review | not started | |
| 9 | Pull request | not started | |

## Spec

| Item | Kind | Source | Test |
|------|------|--------|------|
| Power on | proxy command ON | API docs 3.2 | spec/power_spec.lua |
| Polling interval | property | assumed | |

## Decisions

- <date>: <what was decided> because <why>.

## Open questions

- <the question, and who can answer it>

## Harness gaps

| Call | Checked on the dev controller |
|------|-------------------------------|
| C4:Example | no |
```

- **Status** is `not started`, `in progress`, `passed`, `failed (n)` with
  the number of failed attempts, or `blocked` with the reason.
- **Evidence** is what showed the gate passed or failed: a command and its
  result, a pull request link, a review's must-fix count.
- Every spec item ends up with a test, or a reason it has none.
