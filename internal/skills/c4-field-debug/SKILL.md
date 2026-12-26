---
name: c4-field-debug
description: Investigate and fix a Control4 driver error reported in Anvil, from its reference to a fix confirmed on the next version - read the error, reproduce it with driverforge replay or a Harness unit test, write the failing test, fix, and confirm. Use when given an error reference like POOL-PUMP-4F2A9C1B, or asked why a driver is failing in the field.
metadata:
  driverforge-cli: "{{cli_version}}"
---

# From an Anvil error to a confirmed fix

First read [references/driverforge-rules.md](references/driverforge-rules.md).
It applies throughout.

You don't fix what you haven't seen fail. Every step below produces evidence,
and the fix is done only when the evidence says the error is gone on the new
version. The c4-controller skill covers the commands in detail and the
c4-unit-test skill covers Harness tests; use them alongside this one.

## 1. Read the error

`driverforge get <ref>` reads the whole error group, however long ago it last
occurred; the MCP server's `get_error` reads the same. Note:

- the message, type and stack trace (mapped to source when the build uploaded
  a source map);
- `driver_versions` and `devices`: which versions and controllers it hit, and
  whether a newer version still raises it;
- `latest_event`: the callback it was raised in.

Then run the command in `latest_occurrence.command` for the newest occurrence
whole: the callback's arguments (`payload.args`) and the last log line before
the error (`payload.lastLog`). Its `correlation_id` is the trace ID of the
callback that failed: `driverforge logs --correlation-id <id>` and
`driverforge events --correlation-id <id>` give everything around it.

State the cause you suspect in one sentence, and what would show it. Don't
change code yet.

## 2. Reproduce it

Reproduce on the version that failed, or on the current code if it still
raises the error. Pick the first that applies:

- **Replay on the dev controller.** If the event was captured on a development
  controller, `driverforge replay <traceId> --preview` shows the target and
  the captured arguments, and `--confirm` fires the callback again on the
  driver installed there now. Deploy the code you want to test first, keep the
  version, then read `driverforge errors --version <n>`.
- **Call it on the dev controller.** Replay fires the event on the controller
  that captured it, so use it only when that is a development controller. For
  an error from anywhere else, fire the same callback on the dev controller
  with the captured arguments:
  `driverforge call <callback> '[<captured arguments>]'` for any callback, or
  `driverforge set --property <name> <value>` for a property change, from the
  driver's project after deploying it there. Outside the project, or with
  several instances, add `--driver <file>.c4z` (the installed filename, the
  `driver` field of any telemetry entry) and `--driver-id <id>` (the instance
  on the dev controller, `instances` in a `driverforge deploy` result).
- **In a unit test.** Load the captured arguments, and any payload the driver
  received just before (from the logs around it), into a Harness test that
  calls the same callback. This is the fastest loop, and you need the test in
  step 3 anyway.

If the error depends on something you can't recreate, such as the device's
state at the time, use what the logs say about that state in the test.

If nothing reproduces it, stop. Report the cause you suspected, each attempt,
and what it showed, and ask for the missing piece. Don't ship a guess.

## 3. Write the failing test, then fix

Write a unit test that fails the way the field did: same callback, same
arguments, same error. Run it and see it fail. Then fix the code until it
passes, and run the whole suite. If the fix adds C4 calls, run
`driverforge build --dry-run`.

Fix the cause, not the symptom: a `pcall` around the failing line hides the
error from Anvil without fixing it.

## 4. Confirm on the controller

1. `driverforge deploy`, and keep the new version `<new>`.
2. Fire the failing callback again: `driverforge replay <traceId> --confirm`,
   or the same `call` or `set` as in step 2. Wait for its event with
   `driverforge events --version <new> --correlation-id <newTraceId> --min-events 1 --timeout 30s`.
3. `driverforge errors --version <new>` has no occurrence of the error, and the
   event's `status` shows the callback succeeded.

## 5. Open the pull request

Put the error reference in the description, with the cause, the test that
reproduces it, and how the fix was confirmed. Push, open the pull request, and
watch it until CI is green, fixing failures and answering review comments.

## Report

The cause in one or two sentences; what reproduced it (replay, call or the
unit test); the version the fix was confirmed on and the command that showed
it. Once the fix is released, `driverforge get <ref>` shows whether any newer
version still raises the error.
