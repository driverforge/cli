# Scenarios

A scenario is a script that drives a Control4 driver through a multi-step flow
on a development controller and checks what happened at each step: send a
command, wait, check the driver's reply, its logs, its variables and what the
device it talks to received. `driverforge scenario run` runs one against the
deployed driver, or against your local code while `driverforge run` is
running. `driverforge scenario record` writes one from a session you went
through by hand.

Waits are real time, so scenarios suit end-to-end checks before a release and
unattended runs on a dev controller. Fast checks of single functions belong in
unit tests with busted and Harness.

- [File layout](#file-layout)
- [Steps](#steps)
- [Expectations](#expectations)
- [Matchers](#matchers)
- [Variables](#variables)
- [Test settings](#test-settings)
- [Running](#running)
- [Recording](#recording)
- [Results](#results)

## File layout

Scenarios are YAML files, one scenario per file, kept in the driver repo's
`scenarios/` folder.

```yaml
name: Pause and resume
description: Playback resumes from where it was paused.

vars:
  episode: "e-1042"          # defaults; --var episode=e-7 overrides

steps:
  - name: Reset the mock service
    mock: { reset: true }

  - name: Play an episode
    call:
      function: ReceivedFromProxy
      args: [5001, PLAY_EPISODE, { ID: "${episode}" }]
    expect:
      result: { contains: "ok" }
      logs:
        - { matches: "streaming e-\\d+" }
      mock:
        received:
          - { method: GET, path: "/v1/episodes/${episode}/stream" }

  - wait: 90s

  - name: Pause
    call: { function: ReceivedFromProxy, args: [5001, PAUSE, {}] }
    expect:
      mock:
        received:
          - path: /v1/position
            body: { seconds: { between: [85, 95] } }

  - wait: 5m

  - name: Resume
    call: { function: ReceivedFromProxy, args: [5001, PLAY, {}] }
    expect:
      state:
        variables: { PLAY_STATE: Playing }
```

| Key | Required | Meaning |
| --- | --- | --- |
| `name` | yes | What the scenario checks, in a few words. |
| `description` | no | Anything a reader needs to know. |
| `vars` | no | Variables and their default values. See [Variables](#variables). |
| `steps` | yes | The steps, run in order. |

Unknown keys are an error, so a typo fails the run instead of being ignored.

## Steps

Each step does one thing, named by its key: `call`, `set`, `wait`, `mock` or
`expect`. Any step can have a `name`, which the results use; without one the
step is named after what it does.

Steps run in order. When a step fails, the rest are skipped, because later
steps usually depend on the state an earlier one set up.

### call

Calls a function in the driver, as Control4 would when a person uses the
driver: a callback such as `ExecuteCommand`, `ReceivedFromProxy` or
`UIRequest`, or any global function the driver defines. It goes through the
controller's Anvil agent, exactly like `driverforge call`, and the driver
handles it with whatever code is running now.

```yaml
- call:
    function: ExecuteCommand                # a command
    args: [SET_INPUT, { INPUT: HDMI2 }]
- call:
    function: ReceivedFromProxy             # a message from proxy binding 5001
    args: [5001, SET_LEVEL, { LEVEL: "50" }]
```

| Key | Meaning |
| --- | --- |
| `function` | The function to call, a Lua identifier. For a Control4 callback the driver's own handler runs. |
| `args` | Optional. The arguments, in order, as Control4 would pass them. Control4 passes command parameters as strings, so quote a number that stands for one (`"50"`). An argument can't be null. |

### set

Changes a property and calls `OnPropertyChanged`, like
`driverforge set --property`:

```yaml
- set: { property: Poll Interval, value: "30" }
```

Or points a network connection driver.xml declares at a new address and
reconnects it, like `driverforge set --connection`. Name the connection by its
`connectionname` or binding id; its port stays the one driver.xml declares.
The address holds across a redeploy and a controller restart, until it's
changed in Composer, but a scenario still sets it in its own steps so it
runs the same on any controller:

```yaml
- set: { connection: Device Control, address: "192.168.1.20" }
```

### wait

Pauses for a duration: `500ms`, `90s`, `5m`, `1h30m`.

```yaml
- wait: 90s
```

A wait is real time. To move a mock device's clock instead, use
`mock: { advance: … }`.

### mock

Controls a device mock through the [mock control convention](device-mocks.md).

```yaml
- mock: { reset: true }                          # POST /_mock/reset
- mock: { state: { power: standby } }            # POST /_mock/state
- mock: { advance: 10m }                         # POST /_mock/advance
- mock: { faults: { auth_expired: true } }       # POST /_mock/faults
- mock: { target: cloud, faults: { slow_replies: false } }
```

| Key | Meaning |
| --- | --- |
| `reset` | `true` puts the mock back to its starting state. |
| `state` | Merges these values into the mock's state. |
| `advance` | Moves the mock's clock forward by this duration. |
| `faults` | Switches named faults on (`true`) or off (`false`). |
| `target` | Which mock, by its name in the [test settings](#test-settings). Optional when there is only one. |

One `mock` step can hold several of these. They run in the order reset, state,
faults, advance.

### expect

A step of its own when what you're checking isn't caused by a call, such as a
timer firing or a mock pushing an update:

```yaml
- expect:
    events:
      - { name: OnTimerExpired }
    within: 2m
```

## Expectations

`call`, `set` and `mock` steps can carry an `expect`, and `expect` can be a
step of its own. The step passes only when every expectation in it holds.

| Key | Checks | Source |
| --- | --- | --- |
| `status` | `ok` or `error`: how the callback ended. Defaults to `ok` on every `call` and `set`, so a handler that raises fails the step without saying so. | Telemetry: the callback's event |
| `result` | The handler's return value. | Telemetry: the callback's event |
| `logs` | Each matcher in the list matches at least one log line. | Telemetry |
| `errors` | Each matcher in the list matches at least one error message. | Telemetry |
| `events` | Each entry matches at least one other handler call, by `name`, `args`, `result` and `status`. | Telemetry |
| `state` | The driver's `variables` and `properties`, by name. | The running driver, as `driverforge state` reads it |
| `mock` | The mock's `state`, and the requests it `received`. | The mock, through its control endpoints |
| `within` | How long to keep checking before the step fails. Default `30s`. | |

Telemetry is read for the controller and driver version the scenario runs
against, so another developer's driver, or an earlier version of yours, can't
satisfy an expectation. On a `call` or `set`, `logs` and `errors` are read from
that callback alone (its trace), and `events` from what happened after it
started. On an `expect` step, all three are read from what happened since the
last `call` or `set` started.

Expectations are retried until they all hold or `within` runs out, since
telemetry and devices take a moment to catch up. `status` and `result` wait for
the callback's event; the others are read again about once a second.

### Mock expectations

```yaml
expect:
  mock:
    target: cloud                                # optional with one mock
    state:
      player: { position: { between: [85, 95] } }
    received:
      - { method: POST, path: /v1/position }
      - { path: { matches: "^/v1/episodes/" }, count: 1 }
```

`state` is matched against the `state` object from `GET /_mock/state`.
`received` checks the requests the mock received after the step began: each
entry must match at least one of them, or exactly `count` of them when `count`
is set. A request entry can match `method`, `path`, `query`, `headers`, `body`
and, for devices that don't speak HTTP, `message`.

## Matchers

Wherever a value is checked, it's given as a matcher.

| Matcher | Passes when the value… |
| --- | --- |
| `Playing`, `42`, `true` | equals it. Text and numbers compare as text, so `30` matches `"30"`. |
| `{ equals: … }` | equals it exactly, as JSON, including nested objects and lists. |
| `{ contains: "text" }` | contains the text. A value that isn't text is compared as its JSON. |
| `{ matches: "regex" }` | matches the regular expression ([Go syntax](https://pkg.go.dev/regexp/syntax)). |
| `{ between: [lo, hi] }` | is a number from `lo` to `hi`, inclusive. |
| `{ exists: false }` | is absent. `{ exists: true }` passes for any value that's present. |
| `{ key: matcher, … }` | is an object whose keys match. Other keys are ignored. Dotted keys reach into nested objects: `player.position`. |

A list of matchers in `logs`, `errors`, `events` and `received` means each must
match something; a matcher list is never a value to compare.

## Variables

`${name}` anywhere in a step is replaced with the variable's value before the
step runs. `$${` writes a literal `${`.

Variables come from, in order of precedence:

1. `--var name=value` on the command line.
2. A `capture` on an earlier step.
3. The scenario's `vars`.

`${mock.<name>.host}` is defined for each device mock in the
[test settings](#test-settings): the address the controller reaches it at
(see [Pointing the driver at a mock](#pointing-the-driver-at-a-mock)).
`--var mock.<name>.host=…` overrides it.

A variable used before it has a value is an error, found before the scenario
starts.

`capture` takes values out of a step's result, so a later step can use an ID
the driver only learns at run time:

```yaml
- call: { function: ReceivedFromProxy, args: [5001, BROWSE, { PATH: /favourites }] }
  capture:
    first_station: 'id="([^"]+)"'    # the first group of the first match
- call: { function: ReceivedFromProxy, args: [5001, PLAY_STATION, { ID: "${first_station}" }] }
```

The regular expression is applied to the result as text, as `contains` sees it.
A capture that doesn't match fails the step.

## Test settings

A scenario runs against the project's driver on the selected controller
(`driverforge device select`, or `--device`), so scenarios stay the same on
every controller and need no per-developer settings:

- **The driver** is the file a deploy of the project installs. If it was
  deployed with a build configuration, pass `--configuration` (`-c`), since
  the configuration names the file (`example-tv-mock.c4z`).
- **The instance** is the one installed on the controller. When there's more
  than one, the run fails with `input_required`, lists them in
  `details.driver_ids`, and you choose with `--driver-id`.

`.driverforge/test.json` names the device mocks, and is the same for everyone,
so commit it:

```json
{
  "mocks": {
    "tv": { "port": 8080 }
  }
}
```

| Key | Meaning | Flag |
| --- | --- | --- |
| `mocks.<name>.port` | A mock running on this machine. The CLI reaches its control endpoints at `http://localhost:<port>`. | `--mock name=url` |
| `mocks.<name>.url` | A mock running somewhere else: the base URL of its control endpoints. Use it instead of `port`. | `--mock name=url` |
| `driver` | Optional: the installed driver's filename, when it isn't the project's. | `--driver` |
| `driverId` | Optional: the driver's device ID in the Control4 project, when several instances are installed. | `--driver-id` |

A flag overrides the file.

### Pointing the driver at a mock

The driver runs on the controller, so it can't reach a mock at `localhost`:
that is the controller itself. It needs an address the controller can reach,
which differs on every developer's machine. How the driver gets that address
is the driver's own wire-up:

- **A device on the local network** takes its address from a property or a
  network connection in driver.xml, as an installer would set it. Point it at
  the mock with a `set` step: `${mock.<name>.host}` is the address the
  controller reaches that mock at, worked out the same way as for a build.

  ```yaml
  steps:
    - set: { property: IP Address, value: "${mock.tv.host}" }
    # or, for a network connection:
    - set: { connection: Device Control, address: "${mock.tv.host}" }
  ```

  A connection keeps the port driver.xml declares, so the mock listens on that
  port.
- **A cloud API** takes its base URL from `config.lua`. Add a build
  configuration for the mock: a copy of `config.lua`, since a configuration's
  file replaces it whole, with `${mock.<name>.host}` where the address goes:

  ```lua
  -- config.lua:      return { apiBase = "https://api.example.com", pollSeconds = 30 }
  -- config.mock.lua:
  return { apiBase = "http://${mock.tv.host}:8080", pollSeconds = 30 }
  ```

  `driverforge build`, `deploy`, `sync` and `run` with `-c mock` fill in the
  address the controller reaches the mock at: this machine's address towards
  the selected controller for a mock given by `port`, or the host of its
  `url`. The committed file stays the same for everyone, and a placeholder
  naming a mock that isn't in `test.json` fails the build.

## Running

```sh
driverforge scenario run scenarios/pause-resume.yaml
driverforge scenario run                     # every file in scenarios/
driverforge scenario run scenarios/browse.yaml --var station=s-12
```

Deploy first: a scenario runs against whatever is on the controller. Each
`call` and `set` really calls the driver, with real effects on the devices and
services it controls, the same as `driverforge call`.

### Against local code

While `driverforge run` is running, its stub stands in for your driver on the
controller and hands every call to your local code. Run the same scenario
from a second terminal and it exercises the code on your machine, with
breakpoints, without a deploy:

```sh
driverforge run                                 # terminal 1
driverforge scenario run scenarios/browse.yaml  # terminal 2
```

Nothing in the scenario changes. Telemetry is read for the version your
local code reports.

## Recording

`driverforge scenario record` writes a scenario from handler calls the driver
has already handled: go through the flow once in the Control4 app or on a
touchscreen, then record it.

```sh
driverforge scenario record --since 10m --name "Browse and play" -o scenarios/browse.yaml
```

A recording keeps the calls the scenario has to make again to behave the same:

- each `ExecuteCommand`, `ReceivedFromProxy`, `UIRequest` and `OnPropertyChanged`
  call, the callbacks something outside the driver makes;
- each call to one of the driver's own functions, made with `driverforge call`;
- each connection pointed at a new address with `driverforge set --connection`,
  named as the project's driver.xml names it. Run `scenario record` from the
  driver's repo for these; outside it they're skipped.

Each becomes a `call` or `set` step, with the arguments the driver received, in
the order it received them. Callbacks those calls set off again by themselves,
such as timers, network replies and the SDK restoring a kept address, are left
out. A gap between calls becomes a `wait`. Each step expects the status the
original call ended with.

Values that are likely to change between runs become variables, with the
recorded value as the default: parameters named like IDs, sessions,
navigators, sequence numbers, timers and tokens, and values that look like
generated IDs. Read the file before running it: rename variables, add
`capture` where an ID comes from an earlier reply, and add the expectations
that make it a test.

| Flag | Meaning |
| --- | --- |
| `--since`, `--until` | The window: a duration ago (`10m`) or a time. Default: the last 15 minutes. |
| `--version` | The driver version to record. Default: the newest in the window. |
| `--device` | The controller. Default: the selected one. |
| `--name` | The scenario's name. |
| `-o`, `--output` | Where to write it. Default: stdout. |

## Results

`driverforge scenario run` reports each step as it finishes, and exits 1 when
any scenario fails. Under a coding agent, or with `DRIVERFORGE_OUTPUT=json`,
stdout is one JSON document:

```json
{
  "passed": false,
  "scenarios": [
    {
      "file": "scenarios/pause-resume.yaml",
      "name": "Pause and resume",
      "passed": false,
      "elapsed_ms": 98412,
      "target": {
        "device": "Bench controller",
        "controller": "000FFF000001",
        "driver": "example-media.c4z",
        "driver_id": 412,
        "driver_version": "17"
      },
      "steps": [
        {
          "index": 2,
          "name": "Play an episode",
          "action": "call",
          "status": "failed",
          "elapsed_ms": 30410,
          "trace_id": "4f2a9c1b0d3e4f5a6b7c8d9e0f1a2b3c",
          "checks": [
            { "check": "status", "passed": true },
            {
              "check": "mock.received[0]",
              "passed": false,
              "message": "no request matched",
              "expected": { "method": "GET", "path": "/v1/episodes/e-1042/stream" },
              "actual": [{ "method": "GET", "path": "/v1/episodes/e-1042" }]
            }
          ]
        }
      ]
    }
  ]
}
```

A step's `status` is `passed`, `failed` (an expectation didn't hold),
`error` (the step couldn't be carried out, such as an unreachable agent or
mock) or `skipped` (an earlier step failed). `trace_id` is the callback's
trace ID on a `call` or `set`: pass it to `driverforge get` to read the event
with its logs and errors. When a scenario fails, the error on stderr has the
code `scenario_failed`; a file that can't be read or doesn't validate is
`scenario_invalid`.
