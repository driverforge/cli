# Driver checks

Every build checks the driver before packaging it, and `driverforge fuzz`
runs it under injected faults:

| Command | Checks | Needs |
| --- | --- | --- |
| `driverforge build` | [proxies](#proxies), [OS compatibility](compatibility.md), [driver.xml](#driverxml) and [names](#names), then the build itself | nothing; the proxy rules are downloaded once per version |
| `driverforge fuzz` | [fuzzing](#fuzzing): the driver run under injected faults | Lua 5.1 and Harness |

`driverforge build --dry-run` answers "would this build right now?". It runs
the checks and the whole build, prepackage commands included, in a temporary
directory, then discards the result: no artifact in `dist/`, no version bump
written to `driver.xml`, no postpackage commands. Prepackage commands run
because they can make files the build needs, so any side effect they have
happens on a dry run too. A dry run catches what the checks can't, such as a
file the manifest lists that doesn't exist. Every build, including the one
sync, deploy and run start with, runs the same checks.

Each finding is an error or a warning:

- **Errors** break the driver: Lua that won't parse, a name the Lua reads that
  nothing defines (calling or indexing it raises an error), and malformed
  `driver.xml`. They fail the build before packaging, as `validation_failed`.
- **Warnings** silently do nothing, aren't done yet, or matter only on some
  controllers: proxy commands not yet handled, `driver.xml` actions, commands
  and conditionals no Lua handles yet, properties, events and bindings the Lua
  uses that `driver.xml` doesn't declare, and DriverWorks calls newer than the
  minimum OS. Declaring a proxy or an action doesn't fail anything until it's
  implemented; the warnings list what's left.

Both take `--warnings-as-errors` to fail on warnings too: for CI that
requires full proxy conformance, run `driverforge build --dry-run
--warnings-as-errors`. `driverforge build --no-checks` skips build's checks.

Under a coding agent, or with `DRIVERFORGE_OUTPUT=json`, a failure is a
`validation_failed` error whose `details.validation.issues` lists each error
with a stable `code`, plus `file`, `line` and `name` where they apply, and
`details.validation.warnings` each warning. A build that passes carries the
same report as `checks`; a dry run's `artifact` is `null` and `dry_run` is
`true`.

A check that has nothing to check against is skipped, not failed: the OS check
without a `<minimum_os_version>` in `driver.xml` (`supported_os_undeclared`). A
driver whose `driver.xml` has no `<proxies>` presents none, so the proxies
check passes.

In a terminal, build shows a `checks` row in its frame, with the number of
warnings. After the frame, each check's problems and advisories are listed
under its name in `file(line): error code: message` form, followed by a tip
for each skipped check saying what to declare so it runs. fuzz runs in the
same kind of frame, with a row for its check. Piped, a card takes the
frame's place.

The Lua checks read every `.lua` file under the source directory, so code that
only one build configuration includes still counts. A file that fails to parse
is reported as `lua_parse_error`, and the code checks skip matching until it
parses.

## Proxies

The proxies are the top-level `<proxies>` in `driver.xml`, reported under
structured output as `declared_proxies`.

The command and notification checks use the proxy rules in the Control4
definitions, generated from Snap One's published proxy guides. They cover every
command and notification each proxy can exchange on any OS release, so one
release of the definitions covers every Control4 OS.

The definitions are released on their own, with no sign-in needed to download
them. `.driverforge/config.json` pins a version as `definitionsVersion`, which
`driverforge init` sets to the latest, so a new release can't change what an
unchanged commit's checks report. `driverforge upgrade` offers newer
definitions. A project without a pin uses the latest. Each version is
downloaded once and kept in the user cache directory.

Offline with nothing cached, the build and fuzz warn `proxy_rules_unavailable`,
saying why, and the build goes ahead without the proxy check. The OS check
likewise warns `api_versions_unavailable` and doesn't check DriverWorks calls
against the minimum OS. The definitions
don't have rules for every proxy yet (media service, for one): the build says
which proxies it couldn't check, and under structured output warns
`proxy_rules_unknown` for each.

Every proxy finding is a warning: a driver implements its proxy a command at a
time, and these list what's left.

| Code | Meaning |
| --- | --- |
| `proxy_command_unhandled` | driver.xml declares a capability that expects a command, and no Lua names it |
| `proxy_notification_param_missing` | `C4:SendToProxy` sends a documented notification without a parameter its guide marks required |

No command is required of every driver: Director sends it, and one the driver
doesn't handle does nothing. A capability declared in driver.xml is a promise,
though, and the definitions record which commands each guide says a capability
expects: `<can_reverse>true</can_reverse>` on a fan expects `SET_DIRECTION`. The
finding is reported at the capability's line in driver.xml. A capability set
to `false`, `0` or left empty expects nothing, and one changed at runtime with
`DYNAMIC_CAPABILITIES_CHANGED` isn't seen. Fuzzing sends a command tied to
capabilities only when driver.xml sets one of them.

The check only flags what a guide makes mandatory. A driver needn't send every
notification its proxy documents, and a notification no guide documents, or a
parameter its guide doesn't list, may be the driver's own, so none of those is
a finding.

A finding carries the `proxy` and the guide section's `url`. A `C4:SendToProxy`
to a binding below 1000 sends a command over a connection, not a notification,
so it isn't checked. Only calls that name the notification with a string
literal are checked, and their parameters
only when they're a table constructor with literal keys. Parameter names match
regardless of case, and spaces, hyphens and underscores match each other.
Commands count as handled the same way as `driver.xml` commands, below. To
skip a `C4:SendToProxy`, see [Ignoring findings](#ignoring-findings)
(`ignore-proxy`).

Under structured output `proxy_rules` reports, for each proxy with rules, how
many of its documented commands the Lua handles and which it doesn't.

## Fuzzing

`driverforge fuzz` makes seeded random runs of the driver
under [Harness](https://luarocks.org/modules/driverforge/control4-harness), the
Driverforge test engine for Control4 drivers, with a local Lua 5.1 or LuaJIT. When either is
missing, fuzz shows numbered setup steps. At a terminal it offers to run each
one, asking first, and fuzzes once they're done; elsewhere (CI, a pipe,
`--no-tui`) it prints them and exits (under structured output, a
`runtime_unavailable` error with the steps in `details.steps`): install
whichever of Lua, LuaRocks, a C compiler and the libraries Harness builds on
the machine lacks, with the system's package manager
(Homebrew on macOS, with LuaJIT since Homebrew has no Lua 5.1; apt or apk on
Linux), then `driverforge harness install`.

`driverforge harness install` runs LuaRocks for the Lua fuzz will use, with
the library paths Harness's native modules need, and installs into
`~/.luarocks`, which fuzz searches by itself. `--from <dir>` builds Harness
from a checkout instead. Pass `--lua` to either command to choose the
interpreter.

Each run loads the driver into a project with the system devices every
real project has (Digital Media, the Recently Played agent and a room), and,
for `--steps` steps (default 50):

- sends documented proxy commands with random parameters;
- runs `driver.xml`'s programming the way a dealer or Composer does: presses
  actions, runs commands, changes properties and tests conditionals, mostly
  with values the UI offers and sometimes with ones past its edges. Read-only
  and label properties are left alone;
- moves the clock;
- injects faults into the driver's traffic: HTTP replies that are dropped,
  delayed, garbled, empty or errors; network connections that drop or receive
  garbage; and TCP connections that are refused, reset or garbled.

Then it fails every outstanding request and lets the timers run.

Errors, which fail fuzz:

| Code | Meaning |
| --- | --- |
| `fuzz_driver_error` | An error escaped a driver callback |
| `fuzz_timers_piling` | More than five timers more are pending after the run settles than after startup |
| `fuzz_setup_incomplete` | The driver couldn't start because Harness doesn't provide something it needs, such as a device or variable. Not a driver bug: add it in `spec/harness_ext.lua` |

Warnings, like the static proxy findings:

| Code | Meaning |
| --- | --- |
| `fuzz_notification_param_missing` | The driver sent a documented notification without a required parameter |
| `fuzz_command_unanswered` | A command got no notification and no logged failure by the end of the run |
| `fuzz_condition_not_boolean` | `TestCondition` returned something other than `true` or `false` |

Each finding is reported once, with the `seed` of the first run that produced
it and, in `other_seeds`, the later runs that produced it too. Replay a run
exactly with `driverforge fuzz --seed N`. Set how many runs with `--runs`
(default 20).

In a terminal, fuzz shows its progress while it runs and clears it when it
ends. It then says what it covered, and the findings come last, so they are on
screen when it ends: under a heading such as "Fuzz results: 6 of 20 runs found
problems", each finding sits under the first run that found it, with the
command that replays that run step by step and how many other runs found it
too. Runs that found only findings already listed are counted at the end, with
their seeds. When nothing fails, the last line is the verdict, such as "✓ Fuzz
passed: 20 runs of 50 steps". A replay (`--seed`, or `--runs 1`) lists every
step of the run as a sentence ("answered GET https://… with garbage", "set the
Mode property to \"\""), with each failure at the step it happened.

Structured output adds `fuzz` with `runs`, `steps`, `failed_seeds`, the
`trace` of a replay (every step of the one run), and `coverage`: `started`
(runs that got past loading), `commands_sent`, `commands_covered` and
`commands_documented`, `programming_exercised` and `programming_covered`,
`http_faults`, `connection_faults` and `clock_moves`. When no proxy command
was sent, `no_commands` says why: the driver never loaded, `driver.xml`
declares no proxy, the rules weren't available, or Driverforge has none for
the proxy yet. Fuzz doesn't report the proxy check's static findings; the
build does. Whether the driver's state matches what the far end last reported
depends on the device, so write Harness tests for that.

## driver.xml

The check covers what the [DriverWorks XML guide](https://snap-one.github.io/docs-driverworks-xml/)
states and shipped drivers follow. Rules the guide states that working drivers
break, such as connection id ranges per binding type, aren't checked.

Errors, where `driver.xml` is malformed:

| Code | Meaning |
| --- | --- |
| `control_invalid` | `<control>` isn't `lua_gen` or `av_gen` |
| `driver_type_invalid` | `<driver>` isn't `DriverWorks` |
| `script_encryption_invalid`, `script_jit_invalid` | `<script>`'s `encryption` isn't 0, 1 or 2, or `jit` isn't 0 or 1 |
| `property_name_missing`, `property_duplicate` | A property has no name, or two share one |
| `property_type_missing`, `property_type_unknown` | A property has no `<type>`, or one the guide doesn't list |
| `property_range_invalid` | A ranged property (`RANGED_INTEGER`, `RANGED_FLOAT`, `SCROLL`, `TRACK`) has no numeric `<minimum>` and `<maximum>`, or its minimum is above its maximum |
| `property_default_out_of_range` | A ranged property's `<default>` is outside its range |
| `property_items_missing` | A `LIST` property has no items |
| `property_default_not_item` | A `LIST` property's `<default>` isn't one of its items, exactly |
| `action_name_missing`, `action_name_duplicate` | An action has no name, or two share one |
| `action_command_missing` | An action has no `<command>`, so its button sends nothing the Lua can tell apart |
| `action_command_duplicate` | Two actions share a command, so they run the same code |
| `command_name_missing`, `command_name_duplicate` | A command in `<commands>` has no name, or two share one |
| `param_name_missing`, `param_type_unknown` | An action or command parameter has no name, or a type the guide doesn't list |
| `param_range_invalid`, `param_default_out_of_range`, `param_default_not_item` | As for properties, on a parameter |
| `param_variable_type_invalid` | A `VARIABLE_SELECTOR` parameter's `<variabletype>` isn't boolean, string, number, float, device, media, user or room |
| `event_name_missing`, `event_name_duplicate` | An event has no name, or two share one |
| `event_id_missing`, `event_id_invalid`, `event_id_duplicate` | An event's id is missing, not a whole number, or reused |
| `conditional_name_missing`, `conditional_name_duplicate` | A conditional has no name, or two share one |
| `conditional_id_missing`, `conditional_id_invalid`, `conditional_id_duplicate` | A conditional's id is missing, not a whole number, or reused |
| `conditional_type_missing`, `conditional_type_unknown` | A conditional has no type, or not one of `SIMPLE`, `BOOL`, `NUMBER`, `STRING`, `LIST`, `ROOM`, `DEVICE` |
| `conditional_text_missing` | A `BOOL` conditional lacks `<true_text>` or `<false_text>` |
| `conditional_range_invalid` | A `NUMBER` conditional has no numeric range, or a reversed one |
| `conditional_items_missing` | A `LIST` conditional has no items |
| `conditional_sort_order_invalid` | `<sort_order>` isn't a whole number from 0 |
| `conditional_sort_order_duplicate` | Two conditionals share a `<sort_order>`, so Composer's order is undefined |
| `connection_id_missing`, `connection_id_invalid` | A connection has no id, or not a whole number |
| `connection_type_invalid` | A connection's `<type>` isn't 1 to 7 |
| `connection_facing_invalid` | A connection's `<facing>` isn't 0 to 6 |
| `port_number_invalid` | A port isn't 1 to 65535 |

Warnings, where the Lua uses something `driver.xml` doesn't declare. A read
is `nil` and a call does nothing, so nothing crashes, but the usual cause is a
typo or a rename:

| Code | Meaning |
| --- | --- |
| `property_undeclared` | `Properties["X"]`, `Properties.X`, or `C4:UpdateProperty`, `UpdatePropertyList` or `SetPropertyAttribs` with a literal name that `driver.xml` doesn't declare |
| `event_undeclared` | `C4:FireEvent` or `C4:FireEventByID` with a literal name or id that neither `<events>` nor a `C4:AddEvent` call declares |
| `binding_undeclared` | `C4:SendToProxy`, `SendToNetwork`, `SendToSerial`, `SendIR`, `NetConnect` or `NetDisconnect` with a literal binding id that no connection or proxy declares, and no `C4:AddDynamicBinding` or `C4:CreateNetworkConnection` creates |

When the Lua computes the event an `AddEvent` call adds, or the binding a
create call makes, the matching rule is off: what it declares can't be known.

Warnings, for what isn't implemented yet or has no effect:

| Code | Meaning |
| --- | --- |
| `action_unhandled` | No Lua names the action's command. Actions arrive as `ExecuteCommand("LUA_ACTION", { ACTION = command })` |
| `execute_command_missing` | `driver.xml` declares commands but no Lua defines `ExecuteCommand` |
| `command_unhandled` | No Lua names the command. `ExecuteCommand` receives it by name |
| `custom_select_undefined` | A `CUSTOM_SELECT:<function>` parameter names a function no Lua defines |
| `test_condition_missing` | `driver.xml` declares conditionals but no Lua defines `TestCondition` |
| `conditional_unhandled` | No Lua names the conditional. `TestCondition` receives it by name |
| `event_unfired` | No Lua fires the event or names it. Not reported when the Lua fires an event it computes |
| `event_description_name_missing`, `conditional_description_name_missing` | The `<description>` lacks `NAME`, which Composer replaces with the device's room and name |
| `conditional_sort_order_missing` | Some conditionals have a `<sort_order>` and others don't |
| `connection_id_duplicate` | Two connections share an id |
| `property_range_ignored`, `param_range_ignored` | A `<minimum>` or `<maximum>` on a type that ignores them |
| `property_items_ignored`, `param_items_ignored` | `<items>` on a type that ignores them |

A command or conditional counts as handled when any Lua file names it as a
string or field, as written, with spaces as underscores (`EX_CMD.Do_Thing`), or
in the PascalCase that templates' `ToFunctionName` produces
(`ON_ACTION.GetAuthLink` for `GET_AUTH_LINK`). To skip a property, event or
binding the Lua uses, see [Ignoring findings](#ignoring-findings)
(`ignore-xml`, naming the property, event, or binding id).

## Names

`name_undefined` is a read of a name with no local in scope and no global
that any Lua file assigns or the controller provides. Lua reads such a name as
`nil` rather than failing to load, so a misspelt name, or a `local` a refactor
removed, only shows up at runtime. The controller provides Lua 5.1's standard library,
LuaJIT's `bit` and `jit`, and `C4`, `Properties`, `Variables`, `PersistData`,
`C4Scheduler` and `C4SystemEvents`.

A read that only tests the value isn't reported: `if X then`, `X or default`,
`not X`, `X == nil` and `type(X)`. Reading an optional global this way is
deliberate. Using it inside the guarded block is still a read. To skip a read,
see [Ignoring findings](#ignoring-findings) (`ignore-names`). Reads inside
the embedded Driverforge SDK aren't reported.

## Ignoring findings

Fix a finding where you can. When one is wrong, or is in code you don't own,
skip it in one of two ways.

### Code you don't own: `checks.exclude`

List vendored or generated code in `.driverforge/config.json`:

```json
{
  "checks": { "exclude": ["src/vendor", "src/**/generated_*.lua"] }
}
```

Paths are relative to the project root. `*` and `?` match within a path
segment and `**` across any number of them. A directory excludes everything
under it.

The checks still read excluded files, so the globals they define and the
commands they handle count for the rest of the driver. It doesn't report
findings in them, with three exceptions:

- A file that doesn't parse is still `lua_parse_error`, because the driver
  won't load.
- When excluded code makes an unguarded DriverWorks call newer than
  `<minimum_os_version>`, the OS check warns once, with
  `minimum_os_below_excluded` on `driver.xml`. The warning names the call and
  where it is. The driver will fail on older controllers, so raise the
  minimum, or guard or ignore the call there.
- A pattern that matches no Lua file is `exclude_unused`.

Fuzzing runs the driver, so exclusions don't apply to it.

### A line or a file: ignore comments

| Comment | Skips |
|---|---|
| `-- driverforge:ignore-os` | a DriverWorks call newer than the minimum, or with no documented version. Names (`C4:GetDriverConfigInfoById`) narrow it to those calls |
| `-- driverforge:ignore-names` | an undefined name. Names (`hexdump`) narrow it to those names |
| `-- driverforge:ignore-xml` | a property, event or binding `driver.xml` doesn't declare |
| `-- driverforge:ignore-proxy` | a `C4:SendToProxy` finding |

A comment skips the finding on its own line, or, on a line by itself, on the
next line of code. One comment can hold several directives, and anything after
` -- ` is the reason:

```lua
print(Properties["Debug Mode"], hexdump) -- driverforge:ignore-xml driverforge:ignore-names hexdump

-- driverforge:ignore-os C4:GetDriverConfigInfoById -- checked on 3.3.0: the call is guarded upstream
local info = C4:GetDriverConfigInfoById(id)
```

`driverforge:ignore-file-<check>` skips findings in the whole file, with the
same names. It goes before the file's first line of code:

```lua
-- driverforge:ignore-file-names hexdump -- defined only in debug builds
```

The comments themselves are checked:

| Code | Meaning |
|---|---|
| `ignore_unused` | The comment skipped nothing, because the code was fixed or moved, or nothing was wrong there. Remove it |
| `ignore_unknown` | `driverforge:` followed by something that isn't a check, such as a typo |
| `ignore_misplaced` | An `ignore-file-` comment after the first line of code, which skips nothing |

`ignore_unused` is reported by the check the comment names, when that check
runs. `ignore_unknown`, `ignore_misplaced` and `exclude_unused` are reported
by the names check.
