---
name: c4-device-mock
description: Build a stateful mock of the device or cloud service a Control4 driver talks to, following the Driverforge mock control convention, so the driver runs end to end on the dev controller before, or without, the real thing. Use at the start of a new driver, when a device or service isn't available to test against, or when a scenario needs a device it can reset and fault.
metadata:
  driverforge-cli: "{{cli_version}}"
---

# Device and service mocks

First read [references/driverforge-rules.md](references/driverforge-rules.md).
It applies throughout.

There are two kinds of fake device, for two kinds of test:

- **In unit tests,** Harness plays the far end: its HTTP, network, TCP and
  MQTT peers answer, fail, delay and drop exactly as each test scripts. Test
  every failure case there, with the c4-unit-test skill: it's fast and
  deterministic. Don't build a mock server for that.
- **On the dev controller,** the driver talks to a mock you build with this
  skill: a small stateful server on the controller's network that behaves
  like the real device or service. Scenarios and long unattended runs use it
  to go end to end without the real hardware or a vendor account.

## Building the mock

1. **Start from the spec.** List every request the driver makes and every
   message the device sends on its own, from the vendor's documentation or
   the person's notes. If the vendor publishes an OpenAPI or similar
   description, generate the server or its responses from it.
2. **Write it in what the repo already uses,** in the repo's `mock/` folder,
   with its own README saying how to start it. Keep it small: it is a test
   tool, not a second implementation of the device.
3. **Make it stateful.** A command changes the fake device the way it changes
   the real one, time-based behaviour such as a running cycle moves on with
   the mock's clock, and anything the real device or service pushes (an event
   stream, a webhook, a notification) is pushed too, when its state changes.
4. **For a cloud service, mock its sign-in as well,** so the driver's OAuth or
   token flow runs unchanged, including tokens that expire.
5. **Trace each behaviour** to the doc section it comes from, in a comment
   beside it, or mark it as assumed. Assumptions are the first thing to check
   against the real device.
6. **Implement the control endpoints** below, and test the mock on its own
   before pointing the driver at it.

## The control convention

Every mock serves these alongside the device's own API, over HTTP with JSON
bodies, so a scenario can drive any mock the same way. A scenario's `mock`
step calls them (`reset`, `state`, `faults`, `advance`), and its `mock`
expectation reads `GET /_mock/state`; the c4-controller skill covers the
format:

| Endpoint | Does |
| --- | --- |
| `POST /_mock/reset` | Back to the starting state: no requests recorded, no faults on, the clock at the real time |
| `GET /_mock/state` | The fake device's `state`, every request it received since the reset (`requests`, oldest first), its clock (`time`) and the faults that are on (`faults`) |
| `POST /_mock/state` | Merges the body into the state, as if a person had used the device, and pushes whatever the real device would |
| `POST /_mock/advance` | Moves the mock's clock forward by `{"seconds": n}`, running what would happen in that time |
| `POST /_mock/faults` | Switches a named failure on or off: `{"name": "...", "enabled": true}`. An unknown name is a 400 |
| `GET /_mock/faults` | The faults the mock offers, each with a description, and which are on |

The exact bodies and answers are in
[references/control-convention.md](references/control-convention.md). For an
HTTP device the control endpoints can share its server under `/_mock/`; for
any other protocol, serve them on a port of their own.

Name the state after the device's own documentation, so a scenario reads
naturally. Name faults for what the driver sees, not how the mock does it,
and offer one for each failure the driver must handle: expired credentials,
timeouts, dropped connections, malformed replies, rate limits, and firmware
that answers differently.

## Pointing the driver at it

Run the mock on your machine, on the dev controller's network. Name it in
`.driverforge/test.json` by the port it listens on, and commit that file: it
is the same for everyone.

```json
{ "mocks": { "tv": { "port": 8080 } } }
```

The CLI controls the mock at `http://localhost:8080`. The driver can't: it
runs on the controller, where `localhost` is the controller. How the driver
gets the mock's address is its own wire-up, and the mock uses it rather than
adding one:

- **A device on the local network** takes its address from a property or a
  network connection in driver.xml (`<type>4</type>`). Start each scenario
  that uses the mock by setting whichever the driver uses:
  `${mock.<name>.host}` is the address the controller reaches the mock at.

  ```yaml
  steps:
    - set: { property: IP Address, value: "${mock.tv.host}" }
    # or, for a network connection, by its connectionname or binding id:
    - set: { connection: Device Control, address: "${mock.tv.host}" }
  ```

  A connection keeps the port driver.xml declares, so the mock serves the
  device's protocol on that port, and its control endpoints on the port in
  `test.json`. Its address holds across a redeploy and a controller restart,
  until someone changes it in Composer.
- **A cloud API** takes its base URL from `config.lua`, never a literal in the
  driver code. Create `config.mock.lua` as a copy of `config.lua` with only
  the base URL changed to the mock's address, as `${mock.<name>.host}`. A
  configuration's file replaces `config.lua` whole, so anything left out of
  the copy is missing from the mock build:

  ```lua
  -- config.lua:      return { apiBase = "https://api.example.com", pollSeconds = 30 }
  -- config.mock.lua:
  return { apiBase = "http://${mock.tv.host}:8080", pollSeconds = 30 }
  ```

  Keep the two in step: a setting added to `config.lua` goes in
  `config.mock.lua` too.

  Build, deploy, sync or run with `-c mock`: the CLI fills in the address the
  controller reaches the mock at. Then run the scenarios with
  `driverforge scenario run -c mock`, since the configuration names the
  installed file.

If the driver hard-codes its address, move it into `config.lua` or a property
first; that is a fix to the driver, not to the mock.

The control endpoints don't authenticate. Never expose a mock beyond the
development network.

## When the real thing disagrees

If the real device or service behaves differently from the mock, fix the
driver, then fix the mock so it behaves like the real thing, and add a unit
test for the difference. Note what changed and why. A mock that drifts from
the device makes every scenario that uses it a guess.

## Report

What the mock covers, the faults it offers, how to start it, and every
behaviour still marked as assumed.
