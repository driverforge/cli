# Validating a driver

`driverforge validate` runs every check and exits non-zero when any fails.
Each check also runs alone:

| Command | Checks |
| --- | --- |
| `driverforge validate proxies` | the configured proxies against `driver.xml`, and the commands and notifications the Lua exchanges with them |
| `driverforge validate os` | Lua calls against the oldest `supportedOs` release ([compatibility](compatibility.md)) |
| `driverforge validate xml` | `driver.xml` properties, actions and conditionals against the Lua |
| `driverforge validate globals` | reads of globals that no build defines |

Under a coding agent, or with `DRIVERFORGE_OUTPUT=json`, a failure is a
`validation_failed` error whose `details.validation.issues` lists each problem
with a stable `code`, plus `file`, `line` and `name` where they apply. Warnings
don't fail the run.

The Lua checks read every `.lua` file under the source directory, so code that
only one build configuration includes still counts. A file that fails to parse
is reported as `lua_parse_error`, and the code checks skip matching until it
parses.

## Proxies

`proxy_missing` and `proxy_unconfigured` compare the `proxies` in
`.driverforge/config.json` with the top-level `<proxies>` in `driver.xml`.

The command and notification checks use proxy rules that Driverforge serves to
signed-in accounts, built from Snap One's published proxy guides. Each run
fetches the rules for the configured proxies and supported OS releases and
keeps them in the user cache directory for an hour. Without them — signed out
or offline — validate still runs the other checks and warns
`proxy_rules_unavailable`. A proxy with no rules is warned as
`proxy_rules_unknown`.

| Code | Meaning |
| --- | --- |
| `proxy_command_unhandled` | The proxy sends a command every driver of its type must handle, and no Lua names it |
| `proxy_notification_param_missing` | `C4:SendToProxy` sends a documented notification without a parameter its guide marks required |

Warnings:

| Code | Meaning |
| --- | --- |
| `proxy_notification_undocumented` | `C4:SendToProxy` sends a notification none of the driver's proxies document |
| `proxy_notification_param_undocumented` | A notification is sent with a parameter its guide doesn't list |

A finding carries the `proxy` and the guide section's `url`. Only calls that
name the notification with a string literal are checked, and their parameters
only when they're a table constructor with literal keys. Parameter names match
regardless of case, and spaces, hyphens and underscores match each other.
Commands count as handled the same way as `driver.xml` commands, below. Add
`-- driverforge:ignore-proxy` to a line to skip its `C4:SendToProxy`.

Under structured output `proxy_rules` reports, for each proxy with rules, how
many of its documented commands the Lua handles and which it doesn't.

## Fuzzing

`driverforge validate --fuzz` also runs seeded random sessions of the driver
under [Harness](https://luarocks.org/modules/driverforge/control4-harness), the
Control4 test harness, with a local Lua 5.1. Install it with
`luarocks install driverforge/control4-harness` and `eval "$(luarocks path)"`.
Pass `--lua` to choose the interpreter.

Each session loads the driver and, for `--steps` steps (default 50), sends
documented proxy commands with random parameters, moves the clock, and injects
faults into the driver's traffic: HTTP replies that are dropped, delayed,
garbled, empty or errors; network connections that drop or receive garbage;
and TCP connections that are refused, reset or garbled. Then it fails every
outstanding request and lets the timers run.

| Code | Meaning |
| --- | --- |
| `fuzz_driver_error` | An error escaped a driver callback |
| `fuzz_timers_piling` | More than five timers more are pending after the session settles than after startup |
| `fuzz_notification_param_missing` | The driver sent a documented notification without a required parameter |

Warnings:

| Code | Meaning |
| --- | --- |
| `fuzz_command_unanswered` | A command got no notification and no logged failure by the end of the session |
| `fuzz_notification_undocumented` | The driver sent a notification its proxy doesn't document |

Each finding is reported once, with the `seed` of the first session that
produced it. Replay that session exactly with `--fuzz --seed N`. Structured
output adds `fuzz` with `sessions`, `steps`, `failed_seeds`, and the `trace`
of the first failed session's steps. Run `--sessions` sessions (default 20).
The commands sent come from the proxy rules, so a signed-out run sends none.
Whether the driver's state matches what the far end last reported depends
on the device, so write Harness tests for that.

## driver.xml

| Code | Meaning |
| --- | --- |
| `property_undeclared` | `Properties["X"]`, `Properties.X`, or `C4:UpdateProperty`, `UpdatePropertyList` or `SetPropertyAttribs` with a literal name that `driver.xml` doesn't declare |
| `property_duplicate` | Two properties share a name |
| `action_command_missing` | An action has no `<command>` |
| `action_unhandled` | No Lua names the action's command. Actions arrive as `ExecuteCommand("LUA_ACTION", { ACTION = command })` |
| `test_condition_missing` | `driver.xml` declares conditionals but no Lua defines `TestCondition` |
| `conditional_unhandled` | No Lua names the conditional. `TestCondition` receives it by name |
| `conditional_name_missing`, `conditional_name_duplicate`, `conditional_id_duplicate` | A conditional's name or id is missing or reused |
| `conditional_sort_order_invalid` | `<sort_order>` isn't a whole number from 0 |
| `conditional_sort_order_duplicate` | Two conditionals share a `<sort_order>`, so Composer's order is undefined |

`conditional_sort_order_missing` is a warning: some conditionals have a
`<sort_order>` and others don't.

A command or conditional counts as handled when any Lua file names it as a
string or field, as written, with spaces as underscores (`EX_CMD.Do_Thing`), or
in the PascalCase that templates' `ToFunctionName` produces
(`ON_ACTION.GetAuthLink` for `GET_AUTH_LINK`). Add
`-- driverforge:ignore-xml` to a line to skip its property references.

## Globals

`global_undefined` is a read of a global that no Lua file assigns and the
controller doesn't provide. The controller provides Lua 5.1's standard library,
LuaJIT's `bit` and `jit`, and `C4`, `Properties`, `Variables`, `PersistData`,
`C4Scheduler` and `C4SystemEvents`.

A read that only tests the value isn't reported: `if X then`, `X or default`,
`not X`, `X == nil` and `type(X)`. Reading an optional global this way is
deliberate. Using it inside the guarded block is still a read. Add
`-- driverforge:ignore-globals` to a line to skip it, or
`-- driverforge:ignore-globals X Y` to skip only those names. Reads inside the
embedded Driverforge SDK aren't reported.
