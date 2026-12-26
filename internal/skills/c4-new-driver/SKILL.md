---
name: c4-new-driver
description: Build a new Control4 driver from a spec to a reviewed, green pull request, in stages with a gate after each, resumable across sessions through a plan file. Use when asked to create, scaffold or build a new driver for a device or cloud service end to end.
metadata:
  driverforge-cli: "{{cli_version}}"
---

# Build a new driver

First read [references/driverforge-rules.md](references/driverforge-rules.md).
It applies throughout.

You take a driver from nothing to a pull request that is green and ready for
review, then hand it to the person to approve and merge. You work in stages.
Each stage ends at a gate, and you don't start the next stage until its gate
passes. Other Driverforge skills do the detailed work at each stage:
c4-device-mock, c4-unit-test, c4-proxy-validate, c4-controller and
c4-review-driver. Load each when its stage starts.

## What you need before starting

- The device's or service's protocol or API documentation, or the person's
  notes.
- The Control4 proxies the driver presents, such as light_v2, thermostatV2,
  a media service or a lock, for `<proxies>` in driver.xml. Look up each
  proxy guide through `search_control4_docs`. Some drivers present none, such
  as appliances with no standard proxy.
- The oldest Control4 OS the driver must run on, for driver.xml's
  `<minimum_os_version>`.
- A dev controller: `driverforge device show` names one, and
  `driverforge whoami` succeeds.
- The template to start from, if the repo or the person names one.

If any of these is missing, ask once for all of them together.

## The plan file

Keep `.agent/plan.md` in the repo, in the shape shown in
[references/plan.md](references/plan.md). It holds the stages and each gate's
status, the spec, decisions with their reasons, open questions, and the
Harness gaps. Read it before doing anything: if it exists, carry on from the
first gate that hasn't passed. Update it each time a gate passes or fails, and
commit it with the work. A new session must be able to pick up the work from
this file alone.

If the person corrects you the same way twice, offer to add the rule to the
repo's agent instructions, so later sessions follow it without being told.

## Stages

| # | Stage | Do | Gate |
|---|-------|----|------|
| 1 | Spec | List every command, state, event, property and notification the driver supports, how it authenticates, and how it fails. | Every item traces to a doc section, or is marked as an assumption. |
| 2 | Mock | Build the mock with c4-device-mock. | The mock answers every spec item, and each failure in the spec can be switched on as a fault. |
| 3 | Scaffold | `driverforge new <name>` with the template, passing `--minimum-os`; declare the proxies in driver.xml's `<proxies>`. | `driverforge build`, `busted` and `driverforge doctor` pass on the new driver. |
| 4 | Build against Harness | Write the protocol layer and the proxy adapter, with tests from c4-unit-test. Take a device's address from a property or its network connection, and a cloud API's base URL from `config.lua`, never a literal. Check each proxy with c4-proxy-validate. | All tests pass, every spec item has at least one test, and `driverforge build --dry-run` and `driverforge fuzz` pass. |
| 5 | Dev controller | With c4-controller: write a scenario in `scenarios/` for each flow in the spec, point the driver at the mock (c4-device-mock: a `config.mock.lua` for a cloud API), deploy, then `driverforge scenario run` against the mock. | Every scenario passes, every spec item is exercised by one, and `driverforge errors --version <n>` is empty. |
| 6 | Real device | If the real device or service is available, run the main scenarios against it. | Every difference from the mock is fixed in the driver and in the mock. |
| 7 | Docs and package | Write the documentation and changelog. | The docs match driver.xml, and the package builds. |
| 8 | Review | Start c4-review-driver in a fresh session that hasn't seen this build. Fix every must-fix finding, then review again. | No must-fix findings remain. |
| 9 | Pull request | Push, open the pull request, and watch it as [references/pull-request.md](references/pull-request.md) describes. | CI is green, every finding is fixed or answered, and the pull request is marked ready for review. |

A gate that fails three times in a row is a reason to stop and ask (see the
shared rules). Write what you tried in the plan file first.

## Handing over

Approving and merging are the person's job: you can't approve your own pull
request, and you never merge it. When stage 9's gate passes, add the manual
checks from [references/pull-request.md](references/pull-request.md) to the
description, mark it ready for review, request a reviewer if the repo uses
CODEOWNERS or the person names one, tell the person it's ready, and stop.

Leave stage 9 open in the plan file until the pull request is merged. If a
reviewer leaves comments, the person runs this skill again: it resumes at
stage 9 and goes back to watching the pull request.

## When you finish

Report: the pull request link; what ran against what (mock, real device or
both); what is still mocked or assumed; the open questions from the plan file;
and any Harness gaps, with an offer to send the checked ones upstream as
c4-unit-test describes.
