---
name: c4-proxy-validate
description: Check a Control4 driver against the published spec of every proxy it presents and against the oldest Control4 OS it supports, with driverforge validate and its fuzzer, and fix what fails from the cited proxy guide sections. Use when building or changing a driver's proxy adapter, before a release, or when driverforge validate fails.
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

## 1. Check the config agrees with driver.xml

The proxies a driver presents are listed twice: as `proxies` in
`.driverforge/config.json`, and in driver.xml's `<proxies>` element. Run
`driverforge validate proxies`. `proxy_missing` (in the config, not in
driver.xml) and `proxy_unconfigured` (in driver.xml, not in the config) mean
they disagree: fix whichever side is wrong, and say which you changed. A
`proxies_undeclared` warning means the config lists none; a driver that
presents no standard proxy, such as an appliance, leaves it empty and skips to
step 4.

## 2. Check the proxy rules

The same command checks the driver's Lua against rules built from each
proxy's published guide:

| Code | Means | Fix |
| --- | --- | --- |
| `proxy_command_unhandled` | A command every driver of that proxy type must handle, and no Lua names it | Handle it |
| `proxy_notification_param_missing` | A documented notification sent without a parameter the guide marks required | Send the parameter |
| `proxy_notification_undocumented` (warning) | A notification none of the driver's proxies document | Check the name against the guide; a typo here is a silent bug |
| `proxy_notification_param_undocumented` (warning) | A parameter the guide doesn't list | Check the name, or drop it |

Every finding carries the `proxy` and the `url` of the guide section it comes
from. Read that section in full before fixing: find it with
`search_control4_docs` and read it with `get_control4_doc`, passing the oldest
release in `supportedOs` as `controllerOsVersion`. Fix the driver until every
check passes, and add a unit test for each fix with the c4-unit-test skill:
send the command through Harness and check the notification that comes back.

The rules are served to signed-in accounts. `proxy_rules_unavailable` means
the run had none (signed out or offline) and checked nothing against the
guides: ask the person to run `driverforge login`, then run it again. Don't
report the proxy checks as passed. `proxy_rules_unknown` means a proxy has no
rules yet: say so in the report, and check that proxy's commands and
notifications against its guide by hand, with a unit test for each.

`proxy_rules` in the result lists, per proxy, how many of its documented
commands the driver handles and which it doesn't. Commands that aren't
required can stay unhandled when the driver's capabilities switch them off;
say which and why in the report.

The checks see only `C4:SendToProxy` calls that name the notification with a
string literal, with parameters as a table constructor. When a notification
is built dynamically, test it with c4-unit-test instead. Add
`-- driverforge:ignore-proxy` to a line only when the guide shows the check is
wrong for it, and say why in a comment.

## 3. Fuzz it

`driverforge validate --fuzz` runs seeded random sessions of the driver under
Harness: documented proxy commands with random parameters, the clock moving,
and faults in the driver's traffic (HTTP replies dropped, delayed, garbled or
failed; connections dropped, refused or sent garbage). It needs Lua 5.1 and
Harness installed; `runtime_unavailable` names the install steps.

| Code | Means |
| --- | --- |
| `fuzz_driver_error` | An error escaped a driver callback |
| `fuzz_timers_piling` | Timers keep piling up after the session settles |
| `fuzz_notification_param_missing` | A documented notification sent without a required parameter |
| `fuzz_command_unanswered` (warning) | A command got no notification and no logged failure |
| `fuzz_notification_undocumented` (warning) | A notification its proxy doesn't document |

Each finding's message starts with the seed and step that produced it. For
each one:

1. Replay it exactly: `driverforge validate --fuzz --seed <n>`. The `fuzz`
   result's `trace` lists the steps of the first failed session.
2. Write a failing unit test from those steps with c4-unit-test.
3. Fix the driver, then run the fuzzer again without a seed.

`--sessions` (default 20) and `--steps` (default 50) make a run longer. Fuzz
before a release and after any change to reconnecting, retrying or state
handling. A driver with no proxy has no commands to send, so skip it. The
fuzzer doesn't check that the driver's state matches what the device last
reported; that belongs in unit tests.

## 4. Check the OS, driver.xml and globals

`driverforge validate` without a subcommand runs the proxy checks above and:

- every C4 call against the oldest release in `supportedOs`, reporting
  `api_requires_newer_os` with the call and the OS it needs. Fix it by
  guarding the call with a check that it exists, by using an older
  alternative, or by raising `supportedOs` if the person agrees;
- driver.xml's properties, actions and conditionals against the Lua;
- reads of globals that nothing defines.

Each also runs on its own: `driverforge validate os`,
`driverforge validate xml` and `driverforge validate globals`. Fix every
issue; don't skip or weaken a check to pass.

## Reading the result

Under a coding agent, `driverforge validate` prints one JSON document. When
every check passes it has `valid` true, the `declared_proxies` and
`target_proxies` it compared, `proxy_rules`, `fuzz` when fuzzing, and any
`warnings`. When a check fails it exits 1 with the error
`validation_failed`, and `error.details.validation` holds the same report with
`issues[]`: each has a `code` and `message`, and where they apply the `file`,
`line`, `call`, `proxy`, `url` and `seed`.

## When the guide and the controller disagree

If a rule looks wrong, say so, with the guide section and a capture from the
dev controller showing what the real proxy sends (see the c4-controller
skill). Follow what the controller does, test it, and note the difference in
your report. Don't change the driver to match a rule you've shown to be wrong.

## Report

For each proxy: the commands handled out of those documented, what's
deliberately unhandled and why, and anything without rules. Then the fuzzer's
sessions and any seeds that failed, and the final result of
`driverforge validate`.
