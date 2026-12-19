---
name: c4-pr-review
description: Review one pull request to a Control4 driver - re-run the checks, read the change against the repo's rules, and post findings labelled must-fix or nit. Use when asked to review a PR or merge request, or from a team's CI or reviewer agent on each push.
metadata:
  driverforge-cli: "{{cli_version}}"
---

# Pull request review

First read [references/driverforge-rules.md](references/driverforge-rules.md).
It applies throughout.

1. **Check out the PR's head commit** and note its hash. Your review applies to
   that commit only.
2. **Re-run the checks:** `driverforge build --dry-run`, the repo's tests
   (`busted` if it has a `spec/` folder), `driverforge fuzz`, and the repo's
   own linters.
   Don't trust a CI result you haven't reproduced.
3. **Read the diff** against the repo's agent instructions. Look in particular
   for:
   - code, comments and docs that disagree with each other;
   - the same logic or the same rule written in more than one place;
   - behaviour the change affects that no test covers;
   - anything the c4-review-driver dimensions would flag in the changed lines.
4. **On a re-review,** start from your previous findings: check whether each
   one was fixed, then review only what changed since.
5. **Post the review** with the forge's own tool, such as `gh` on GitHub or
   `glab` on GitLab. Put each finding on its line, labelled must-fix or nit,
   with its evidence. End with the commands you ran and the commit you
   reviewed. Request changes if any must-fix remains; approve only the commit
   you checked.

## In CI

The checks need the `driverforge` CLI and the repo's test tools on the runner,
and no controller. The proxy check needs sign-in for the proxy
rules, and warns without it; `driverforge fuzz` needs Lua 5.1 and Harness.
In CI, fuzz with random seeds like anywhere else: a failure prints the seed
that reproduces it, so quote that seed in the review and replay it with
`--seed`.
Post with the job's own token, and never print it.
