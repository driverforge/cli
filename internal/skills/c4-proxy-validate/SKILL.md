---
name: c4-proxy-validate
description: Check a Control4 driver against the published spec of every proxy it presents and against the oldest Control4 OS it supports, with driverforge build --dry-run, fuzz it with driverforge fuzz, and fix what fails from the cited proxy guide sections. Use when building or changing a driver's proxy adapter, driver.xml programming, or reconnect and retry handling, before a release, or when a build's checks fail.
metadata:
  driverforge-cli: "{{cli_version}}"
---

# Proxy validation

First read [references/driverforge-rules.md](references/driverforge-rules.md).
It applies throughout.

A proxy is the standard face a driver shows Control4: light_v2, thermostatV2,
a media service, a lock. The Control4 app, programming and other drivers talk
to the proxy, and expect the driver behind it to handle the commands the proxy
guide documents and to send the notifications it documents, with the
documented parameters. A driver that gets one wrong looks fine until someone
uses that control.

## 1. Check driver.xml declares the right proxies

The proxies a driver presents are the ones in driver.xml's `<proxies>`
element; the build checks against those. Run `driverforge build --dry-run`
and confirm the `declared_proxies` in its `checks` are what the driver should
present, fixing driver.xml if not. A driver that presents no standard proxy, such as an appliance, has no
`<proxies>`; skip to step 4.

## 2. Check the proxy rules

The same build checks the driver's Lua against rules built from each
proxy's published guide. Every proxy finding is a warning, so a proxy can be
implemented a command at a time; the warnings are what's left:

| Code | Means | Fix |
| --- | --- | --- |
| `proxy_command_unhandled` | driver.xml declares a capability that expects the command, and no Lua names it; reported at the capability's line | Handle it, or drop the capability if the device can't do it |
| `proxy_notification_param_missing` | A documented notification sent without a parameter the guide marks required | Send the parameter |

No command is required on its own: an unhandled one does nothing. The
capabilities in driver.xml decide which commands must be handled, so check
they match what the device can do.

The check only flags what a guide makes mandatory. A notification no guide
documents, or an extra parameter, may be the driver's own and isn't flagged,
so check by eye that a documented notification's name and parameters are
spelled as its guide spells them: Director ignores a misspelt notification.

Every finding carries the `proxy` and the `url` of the guide section it comes
from. Read that section in full before fixing: find it with
`search_control4_docs` and read it with `get_control4_doc`, passing driver.xml's
`<minimum_os_version>` as `controllerOsVersion`. Fix the driver until every
check passes, and add a unit test for each fix with the c4-unit-test skill:
send the command through Harness and check the notification that comes back.

The rules come from the Control4 definitions the project pins in
`.driverforge/config.json`. `proxy_rules_unavailable` means the run had none
and checked nothing against the guides; its message says why, such as being
offline with nothing cached or a pinned version that isn't published. Fix
that and run it again. Don't report the proxy checks as passed.
`api_versions_unavailable` is the same for the OS check: the calls weren't
checked against the minimum OS, so don't report it as passed either. `proxy_rules_unknown` means a proxy has no
rules yet: say so in the report, and check that proxy's commands and
notifications against its guide by hand, with a unit test for each.

`proxy_rules` in the result lists, per proxy, how many of its documented
commands the driver handles and which it doesn't. Commands that aren't
required can stay unhandled when the driver's capabilities switch them off;
say which and why in the report.

The checks see only `C4:SendToProxy` calls that name the notification with a
string literal, with parameters as a table constructor. When a notification
is built dynamically, test it with c4-unit-test instead. Add
`-- driverforge:ignore-proxy -- <why>` to the line, or the line above, only
when the guide shows the check is wrong for it.

## 3. Fuzz it

`driverforge fuzz` makes seeded random runs of the driver under
Harness: documented proxy commands with random parameters; driver.xml's
actions, commands, properties and conditionals with values the UI offers and
values past its edges; the clock moving; and faults in the driver's traffic
(HTTP replies dropped, delayed, garbled or failed; connections dropped,
refused or sent garbage). It needs Lua 5.1 and Harness installed;
`runtime_unavailable` names the install steps.

| Code | Means |
| --- | --- |
| `fuzz_driver_error` | An error escaped a driver callback |
| `fuzz_timers_piling` | Timers keep piling up after the run settles, or multiply until the run stops |
| `fuzz_setup_incomplete` | The driver couldn't start because Harness lacks something it needs; not a driver bug |
| `fuzz_condition_not_boolean` (warning) | `TestCondition` returned something other than true or false |
| `fuzz_notification_param_missing` (warning) | A documented notification sent without a required parameter |
| `fuzz_command_unanswered` (warning) | A command got no notification and no logged failure |

Each finding's message starts with the seed and step that produced it. For
each one:

1. Replay it exactly: `driverforge fuzz --seed <n>`. The replay's `fuzz`
   result has a `trace` listing every step of that run.
2. Write a failing unit test from those steps with c4-unit-test.
3. Fix the driver, then run the fuzzer again without a seed.

`fuzz_setup_incomplete` names what Harness refused. Add it to the project's
`spec/harness_ext.lua` (see the c4-unit-test skill), so fuzzing and the unit
tests both get further, and run the fuzzer again.

Read `fuzz.coverage` before reporting a pass: it says how many proxy commands
were sent and how many of the documented ones they covered, how often
driver.xml's programming ran, and how many requests, connections and clock
moves were faulted. `no_commands` says why no proxy command was sent, when
none was. A pass that sent nothing tested only start-up: say so, and why.

`--runs` (default 20) and `--steps` (default 50) make fuzzing longer. Fuzz
before a release and after any change to reconnecting, retrying, state
handling or driver.xml. The fuzzer doesn't check that the driver's state
matches what the device last reported; that belongs in unit tests.

## 4. Check the OS, driver.xml and names

Every build runs these checks alongside the proxies and fails before
packaging on their errors; `driverforge build --dry-run` runs them, and the
whole build, without writing an artifact:

- every C4 call against driver.xml's `<minimum_os_version>`, reporting
  `api_requires_newer_os` with the call and the OS it needs. Fix it by
  guarding the call with a check that it exists, by using an older
  alternative, or by raising `<minimum_os_version>` if the person agrees.
  `minimum_os_below_sdk` means the minimum is older than the embedded
  Driverforge SDK can run on: raise it to the version given, since the
  driver can't run below it whatever its own code does;
- driver.xml against the DriverWorks XML guide, and against the Lua;
- reads of names that nothing defines: no local in scope, no global any file assigns.

Fix every issue, and every warning you can; don't skip or weaken a check to
pass. `--warnings-as-errors` on `build` or `fuzz` fails on warnings too.

## Reading the result

Under a coding agent, `driverforge build --dry-run` prints one JSON document.
When it passes, its `checks` have `valid` true, the `declared_proxies` from
driver.xml, `proxy_rules`, and any `warnings`. When a check fails it exits 1
with the error `validation_failed`, and `error.details.validation` holds the
same report with `issues[]`: each has a `code` and `message`, and where they
apply the `file`, `line`, `call`, `proxy`, `url` and `seed`. `driverforge fuzz`
reports the same way, with `fuzz` holding the runs, failed seeds and
coverage, and for a replay (`--seed`) the `trace` of every step.

## When the guide and the controller disagree

If a rule looks wrong, say so, with the guide section and a capture from the
dev controller showing what the real proxy sends (see the c4-controller
skill). Follow what the controller does, test it, and note the difference in
your report. Don't change the driver to match a rule you've shown to be wrong.

## Report

For each proxy: the commands handled out of those documented, what's
deliberately unhandled and why, and anything without rules. Then the fuzzer's
runs, what they covered, any seeds that failed, and the final results of
`driverforge fuzz` and `driverforge build --dry-run`.
