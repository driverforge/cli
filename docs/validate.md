# Validating a driver

`driverforge validate` runs every check and exits non-zero when any fails.
Each check also runs alone:

| Command | Checks |
| --- | --- |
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
