# Commands

Written for driverforge `{{cli_version}}`. `driverforge <command> --help` is the
authority if anything here disagrees; under a coding agent it is JSON, listing
each flag's `name`, `shorthand`, `type`, `default` and `usage`.

## logs, errors, events

`driverforge logs`, `driverforge errors` and `driverforge events` share one flag set
and one output shape. They differ in the entries they read and a few filters.

### Scope

| Flag | Environment | Meaning |
| --- | --- | --- |
| `--org` | `DRIVERFORGE_ORG` | Organization slug, name or id |
| `--project` | `DRIVERFORGE_PROJECT` | Project slug, name or id |
| `--device` | `DRIVERFORGE_DEVICE` | Device name, hostname, hardware id or id |
| `--version` | | A version number, or `latest` (the highest version in the device's telemetry) |

Precedence is flag, then environment, then the repo's `.driverforge/config.json`
(org and project), then the selected org and device. The device falls back to the
org's only device; with several and none selected the read fails with
`context_ambiguous` rather than choosing. Nothing prompts.

Pass the number `driverforge deploy` returned. Someone else may deploy to the same
controller, so read your own version rather than `latest`.
`driverforge sync` keeps the version.

### Window and paging

| Flag | Meaning |
| --- | --- |
| `--since` | Start: a duration back from now (`30s`, `10m`, `2h`) or an RFC 3339 time |
| `--until` | End, in the same forms |
| `--tail` | Newest N entries, returned oldest first. Default 100, max 1000 |
| `--before` | Page backwards: pass `next_cursor` from the previous response |

### Filters

| Flag | Applies to | Meaning |
| --- | --- | --- |
| `--grep` | all | Go RE2 regular expression over the message and the serialised payload |
| `-i`, `--ignore-case` | all | Make `--grep` case-insensitive |
| `--correlation-id` | all | Only entries from one callback invocation (its trace id) |
| `--level` | logs, errors | Comma-separated levels: `trace`, `debug`, `info`, `warn`, `error`, `fatal` |
| `--name` | events | The callback name, such as `ExecuteCommand` |
| `--field key=value` | all, repeatable | Facets. logs: `controller`, `driver`, `level`. errors: `controller`, `driver`. events: `controller`, `driver`, `name`, `status` |

### Waiting and streaming

| Flag | Meaning |
| --- | --- |
| `--until-match` | Wait until an entry matching this regular expression arrives |
| `--min-events` | Wait until this many entries pass the filters |
| `--timeout` | Longest wait. Default 30s when a stop condition is set; max 10m |
| `-f`, `--follow` | Stream entries as they arrive, until interrupted or `--timeout` |

A wait first reads what already exists in the window, then watches live entries. It
returns as soon as the stop condition holds, so a generous `--timeout` costs nothing
when the entry arrives quickly. Not met in time: exit 3.

With `--follow`, stdout carries one JSON entry per line, and the scope, warnings and
wait outcome arrive as JSON lines on stderr. Always bound it with `--timeout`.

### Output

| Flag | Meaning |
| --- | --- |
| `-o`, `--output` | `text`, `json` or `jsonl`. Defaults to JSON under a coding agent; `jsonl` when following |
| `--max-payload-bytes` | Cap each entry's message or payload. Default 65536; 0 for no cap |

## get

`driverforge get <id>` fetches one entry with its full payload. A log or error id is
a UUID; an event's id is its 32-character trace id, which is also the
`correlation_id` of the logs and errors raised inside it.

`driverforge get <ref>` fetches an error group: every occurrence of one error. Its
reference is `<PROJECT-SLUG>-<FINGERPRINT>`, such as `POOL-PUMP-4F2A9C1B`, the
form the web app shows and people quote. The reference names its project, and the
group is found however long ago it last occurred.

| Flag | Meaning |
| --- | --- |
| `--type` | `log`, `error`, `event` or `error_group`, to skip the lookup. A reference is recognised without it |
| `--org`, `--project` | Scope, as above. `get` reads the whole project, so it takes no device |
| `-o`, `--output` | `text` or `json` |
| `--max-payload-bytes` | Cap an entry's payload. Default 0: no cap. Not for error groups |

The `payload_truncated` warning lists a ready-to-run `get` command for each entry
it cut.

## call, set, state

Each talks to one installed driver through the Anvil agent on the controller:
by default the project's driver and its one instance. Under `driverforge run`
they reach your local code.

| Flag | Meaning |
| --- | --- |
| `-c`, `--configuration` | The configuration the driver was deployed with, which names its file |
| `--driver` | Another installed driver's filename, including `.c4z`: the `driver` field of any telemetry entry |
| `--driver-id` | The instance's Control4 device ID, when there's more than one: `instances` from a `driverforge deploy` result, or `deviceId` from `driverforge replay <traceId> --preview`. With several and no flag, the command fails with `input_required` and `details.driver_ids` |
| `--device` | The controller; defaults to the selected one |

`driverforge call <function> [arguments]` runs a function in the driver: a
Control4 callback such as ExecuteCommand, ReceivedFromProxy, UIRequest or
OnTimerExpired, or any global function the driver defines. The arguments are
one JSON array, passed in order; omit it for none. An argument can't be null.

```sh
driverforge call ExecuteCommand '["SET_LEVEL",{"LEVEL":"50"}]'
driverforge call ReceivedFromProxy '[5001,"ON",{}]'
driverforge call UIRequest '["GET_QUEUE",{}]' --driver <file>.c4z --driver-id <id>
```

For a Control4 callback it runs the driver's own handler, so
`call OnDriverLateInit` reruns the driver's late init. A function the driver
doesn't define is recorded as an event with `payload.implemented: false`. Its return
value is the event's `payload.result`.

`driverforge set` changes one thing per run, given by a flag, with the new
value after it:

| Flag | Changes |
| --- | --- |
| `--property <name>` | A property, firing OnPropertyChanged. An empty value clears it |
| `--connection <name>` | The address of a network connection driver.xml declares (`<type>4</type>`), as the Connections tab in Composer does. Name it by its `connectionname` or binding id |

For a connection, the driver calls `C4:SetBindingAddress`, then reconnects
each port driver.xml marks to auto-connect; the port stays the one driver.xml
declares. The change is recorded as a `SetBindingAddress` event, and the
reconnect as the driver's `OnConnectionStatusChanged`. A name driver.xml doesn't declare fails with
`usage_error` and lists the connections in `details.connections`.

Both return as soon as the agent accepts the request, with
`{"status": "accepted", "traceId"}`. The callback runs on the controller after
that: wait for its event with `--correlation-id <traceId>` before reading what
it did.

`driverforge state` writes the driver's current `properties` and `variables`
as one JSON document. Secrets are redacted. It needs a driver built with an
SDK that answers state reads.

## replay

`driverforge replay <traceId>` fires any captured callback again, with the
arguments it was captured with, on the controller and driver instance that
recorded it. The trace ID is the event's `id` (and the `correlation_id` of its
logs and errors). Pass exactly one of:

| Flag | Meaning |
| --- | --- |
| `--preview` | Show the target (`controller`, `deviceId`) and the captured arguments (`defaults`). Changes nothing |
| `--confirm` | Run it. The callback has real effects on the development controller |
| `--invocation` | With `--confirm`: the edited invocation, as the JSON object `--preview` showed: `{"kind": "call", "name", "args"}`, or `{"kind": "property", "name", "value"}` for a property change. Only the arguments or value may change |
| `--org`, `--project` | Scope, as above |

It returns `{"status": "queued", "traceId", "replayOf"}`. The new `traceId` is
the replayed callback's: wait on it as for `call`. The event runs against
whatever version is installed now, so deploy the code you want to test first
and read with that version.

## run

`driverforge run` runs the driver's Lua on this machine while a stub on the
controller forwards every callback to it and carries out its C4 calls. Saving
a source file reloads it; the next trigger runs the new code. It keeps running
until stopped, so start it in the background and stop it when done.

| Flag | Meaning |
| --- | --- |
| `--device` | The controller to run against |
| `-c`, `--configuration` | The build configuration to run |
| `--no-reload` | Don't reload when source files change |
| `--deploy-on-exit` | When stopped, build and deploy the driver in place of the stub |

The stub stays installed after `run` stops: `driverforge deploy` (or
`--deploy-on-exit`) puts the real driver back. The stub reports the
session's logs and events to Anvil unless `run` warns that it has no driver
token; a session has no version of its own, so read them with
`--since <marker>`.

## Around the loop

| Command | Use |
| --- | --- |
| `driverforge deploy` | Build and install the driver with a new version, reloading it. The result carries `version` and `state` |
| `driverforge deploy --location <room> [--name <name>] [--properties '{"Name": "value"}']` | A first deploy: add a driver that isn't in the project yet to a room, without prompts. Without `--location` it fails with `input_required` and lists the rooms in `details.locations` |
| `driverforge sync` | Hot-swap the Lua without a reload. Same version; OnDriverInit and OnDriverLateInit don't re-run |
| `driverforge device list` | The org's controllers |
| `driverforge device select` | Choose the default controller. Interactive: ask the developer to run it, or pass `--device` instead |
| `driverforge device capabilities` | Check the Anvil agent on the controller answers |
| `driverforge init` | Set a driver up: embed the SDK and link or create its project. Every answer is a flag; preview with `--dry-run`, apply with `--yes` (see instrumenting.md) |
| `driverforge doctor` | Check the driver's SDK wiring |
| `driverforge whoami` | Check the sign-in |
