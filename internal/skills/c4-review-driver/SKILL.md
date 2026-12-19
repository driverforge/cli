---
name: c4-review-driver
description: Review a whole Control4 driver before release across a fixed set of dimensions, with every finding labelled must-fix or nit and backed by evidence. Use before a release, at the review stage of a new driver, or when asked for a full review of a driver.
metadata:
  driverforge-cli: "{{cli_version}}"
---

# Full driver review

First read [references/driverforge-rules.md](references/driverforge-rules.md).
It applies throughout.

Run in a fresh session that hasn't seen the driver being built. You review the
driver as it stands, not the story of how it was written.

## Before reviewing

1. Read the repo's agent instructions. If they have a "Review dimensions"
   section, add those to the list below. Their house rules count as review
   criteria.
2. Run the checks yourself: `driverforge build --dry-run`, the repo's tests
   (`busted` if it has a `spec/` folder), `driverforge fuzz`, and the repo's
   own linters. Their failures are must-fix findings.

## Dimensions

Review each one separately, using a separate agent per dimension if your tool
has them, so none gets skimmed:

1. Features: everything in the spec, or the stated scope, works.
2. Validation: `driverforge build --dry-run` passes, covering the proxies,
   every C4 call on driver.xml's `<minimum_os_version>`, driver.xml against
   the code, and names nothing defines; and `driverforge fuzz` passes, with
   its coverage showing it reached the proxy commands and driver.xml
   programming.
3. State after a reboot, going offline and reconnecting.
4. Polling, backoff and timers: nothing leaks, spins or piles up.
5. Auth, secrets and redaction in logs.
6. Saved data, and upgrading from the previous version.
7. Error handling and Anvil instrumentation.
8. Memory and CPU on the controller.
9. driver.xml consistency: properties, actions, events and conditionals.
   `driverforge build --dry-run` checks properties, actions, commands, events,
   connections and conditionals against the code; check what the Lua computes
   (event names, binding ids) by reading it.
10. Lua style and LuaDoc.
11. Docs match behaviour.
12. Changelog and version.
13. Tests: every spec item covered.
14. Packaging and licensing.

## Findings

Each finding has a file and line, the dimension, must-fix or nit, and the
evidence: a command you ran and its output, or a doc section from the Anvil
MCP. No evidence, no finding.

Before reporting, check each must-fix finding a second time, on its own. Drop
any you can't confirm.

## Report

Must-fix findings first, then nits, then a short list of the commands you ran.
Say plainly whether the driver is ready to release.
