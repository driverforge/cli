# Scenarios

Written for driverforge `{{cli_version}}`. A scenario is a YAML file in the
repo's `scenarios/` folder that drives the driver through a multi-step flow on
the dev controller and checks what happened at each step. Waits are real time,
so scenarios are for end-to-end checks; single behaviours belong in unit tests.

## A scenario

```yaml
name: Pause and resume
description: Playback resumes from where it was paused.

vars:
  episode: "e-1042"          # --var episode=e-7 overrides

steps:
  - name: Reset the mock service
    mock: { reset: true }

  - name: Play an episode
    call:
      function: ReceivedFromProxy
      args: [5001, PLAY_EPISODE, { ID: "${episode}" }]
    expect:
      logs:
        - { matches: "streaming e-\\d+" }
      mock:
        received:
          - { method: GET, path: "/v1/episodes/${episode}/stream" }

  - wait: 90s

  - name: Resume
    call: { function: ReceivedFromProxy, args: [5001, PLAY, {}] }
    expect:
      state:
        variables: { PLAY_STATE: Playing }
```

Unknown keys are an error, so a typo fails the run instead of being ignored.

## Steps

| Step | Does |
| --- | --- |
| `call` | `function` and `args`, a list passed in order: `{function: ExecuteCommand, args: [START, {ID: "7"}]}`, `{function: ReceivedFromProxy, args: [5001, "ON", {}]}`, or any callback or function the driver defines. Like `driverforge call` |
| `set` | `property` and `value`: a property change and OnPropertyChanged. Like `driverforge set` |
| `wait` | Pauses in real time: `500ms`, `90s`, `5m` |
| `mock` | `reset`, `state`, `faults` (`{name: true}`), `advance` (a duration) and `target`, through the mock's control endpoints |
| `expect` | Checks something no call caused, such as a timer firing |

Any step can have a `name`. When a step fails, the rest are skipped.

## Expectations

`call`, `set` and `mock` steps can carry an `expect`:

| Key | Checks |
| --- | --- |
| `status` | `ok` or `error`. Defaults to `ok` on every `call` and `set`, so a handler that raises fails the step |
| `result` | The handler's return value |
| `logs`, `errors` | Each matcher matches at least one log line or error message |
| `events` | Each entry matches another handler call by `name`, `args`, `result` and `status` |
| `state` | The driver's `variables` and `properties`, as `driverforge state` reads them |
| `mock` | The mock's `state`, and the requests it `received` after the step began (each entry matches one, or exactly `count`) |
| `within` | How long to keep retrying the checks. Default `30s` |

Telemetry is read for the controller and driver version the run is against, so
another developer's driver or an older version can't satisfy an expectation.

## Matchers

| Matcher | Passes when the value |
| --- | --- |
| `Playing`, `42` | equals it, compared as text |
| `{ equals: … }` | equals it exactly, as JSON |
| `{ contains: "text" }` | contains the text |
| `{ matches: "regex" }` | matches the regular expression |
| `{ between: [lo, hi] }` | is a number in the range, inclusive |
| `{ exists: false }` | is absent (`true`: present) |
| `{ key: matcher }` | is an object whose keys match; dotted keys reach in, such as `player.position` |

## Variables

`${name}` is replaced before a step runs. Values come from `--var name=value`,
then a `capture` on an earlier step (a regular expression over the step's
result, first group of the first match), then the scenario's `vars`. A
variable used before it has a value is an error found before the run starts.

## Test settings

A run targets the project's driver on the selected controller: the file a
deploy installs (pass `-c <configuration>` if it was deployed with one) and
the one instance installed. With several instances it fails with
`input_required` and `details.driver_ids`; pick one with `--driver-id`.

`.driverforge/test.json` names the device mocks and is committed:

```json
{ "mocks": { "tv": { "port": 8080 } } }
```

`port` is a mock on this machine, controlled at `http://localhost:<port>`;
`url` is one elsewhere. `--mock name=url`, `--driver` and `--driver-id`
override it.

The driver on the controller can't reach `localhost`. A cloud driver's base
URL comes from `config.lua`, so the mock build configuration,
`config.mock.lua`, is a copy of it (a configuration's file replaces
`config.lua` whole) with `apiBase = "http://${mock.tv.host}:8080"`, and
`build`, `deploy`, `sync` and `run` with `-c mock` fill in the address the
controller reaches the mock at. A device driver's address is a property or
a network connection in driver.xml. Start the scenario by setting whichever
the driver uses, where `${mock.<name>.host}` is the same address:
`set: { property: IP Address, value: "${mock.tv.host}" }`, or
`set: { connection: Device Control, address: "${mock.tv.host}" }`. A
connection keeps the port driver.xml declares, so the mock listens on it.

## Running

```sh
driverforge scenario run                                   # every file in scenarios/
driverforge scenario run scenarios/browse.yaml --var station=s-12
```

Deploy first: a scenario runs against whatever is on the controller, and each
`call` and `set` really calls the driver. While `driverforge run` is up, the
same command exercises your local code instead, with no deploy.

## Results

Under a coding agent the run prints one JSON document: `passed`, and
`scenarios[]`, each with its `file`, `target` (`device`, `driver`,
`driver_id`, `driver_version`) and `steps[]`. A step has `status` (`passed`,
`failed`, `error` when it couldn't be carried out, `skipped`), `elapsed_ms`,
`trace_id` on a `call` or `set`, and `checks[]`, each with `check`, `passed`,
and on failure `message`, `expected` and `actual`.

A failed scenario exits 1 with `scenario_failed`; a file that doesn't parse or
validate is `scenario_invalid`, a usage error. For a failed step, read its
`expected` against `actual` first, then `driverforge get <trace_id>` for the
callback with its logs and errors.

## Recording

```sh
driverforge scenario record --since 10m --name "Browse and play" -o scenarios/browse.yaml
```

Writes a draft from the calls the scenario has to make again: the
ExecuteCommand, ReceivedFromProxy, UIRequest and OnPropertyChanged callbacks,
calls to the driver's own functions made with `driverforge call`, and
connections pointed at a new address with `set --connection` (named from the
project's driver.xml, so record from the driver's repo). Timers, network
replies and other callbacks those calls set off again are left out. One `call`
or `set` per call, `wait` for the gaps, and the status each call ended with. Values
likely to change between runs become variables. A changed property starts
with a `set` back to the value it had when the recording began, so the steps
replay from the same state. A redacted property value becomes an empty
variable to fill in. It is a draft: read it,
rename variables, add `capture` where an ID comes from an earlier reply, and
add the expectations that make it a test.
