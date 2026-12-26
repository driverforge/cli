# Device mocks

A device mock stands in for the device or cloud service a driver talks to, so
the driver can run on a development controller end to end without the real
hardware or vendor account. Driverforge doesn't ship a mock server: each
driver's mock is written for its device's protocol, usually alongside the
driver in its repo's `mock/` folder. What Driverforge defines is how every mock
is controlled, so [scenarios](scenarios.md) can drive any of them the same way.

A mock serves two things:

- **The device's own API**, which the driver talks to as it would the real
  device: HTTP, a TCP protocol, whatever the device speaks. It answers from a
  fake device's state and changes that state as a real device would.
- **The control endpoints** below, over HTTP, which a scenario uses to reset
  the fake device, read and change its state, move its clock and switch
  failures on.

Run the mock where the controller can reach it, usually your own machine on
the same network, and name it in the repo's
[test settings](scenarios.md#test-settings) with the port it listens on.
[Pointing the driver at a mock](scenarios.md#pointing-the-driver-at-a-mock)
covers how the driver finds it. For an HTTP device, the control
endpoints can share the device API's server under `/_mock/`; for any other
protocol, serve them on a port of their own.

## Control endpoints

All bodies are JSON (`Content-Type: application/json`). A failure answers
with a 4xx or 5xx status and `{"error": "what went wrong"}`. The control
endpoints don't authenticate: a mock is a development tool on a private
network, and must not be exposed beyond it.

### POST /_mock/reset

Puts the mock back as it started: its starting state, no requests received,
no faults on and its clock at the real time. Answers `204 No Content`, or
`200` with the same document as `GET /_mock/state`.

### GET /_mock/state

What the fake device is doing and what it has received.

```json
{
  "state": {
    "power": "on",
    "input": "HDMI2",
    "player": { "status": "paused", "position": 88 }
  },
  "requests": [
    {
      "at": "2026-12-10T09:30:01.250Z",
      "method": "POST",
      "path": "/v1/position",
      "query": {},
      "body": { "seconds": 88 }
    }
  ],
  "time": "2026-12-10T09:35:01.250Z",
  "faults": ["slow_replies"]
}
```

| Key | Meaning |
| --- | --- |
| `state` | The fake device's state, as an object. Its shape is the mock's own: name things as the device's documentation does, so a scenario reads naturally. |
| `requests` | Every request received since the last reset, oldest first. A mock only appends to it, and only a reset clears it: scenarios rely on that to tell which requests came after a step. |
| `time` | The mock's clock, as an RFC 3339 time. |
| `faults` | The names of the faults that are on. |

Each request records what the driver sent. For HTTP: `at`, `method`, `path`,
`query` (an object of names to values), `headers` (optional, with credentials
removed) and `body` (JSON when it parses, text otherwise). For any other
protocol: `at` and `message`, the message as text, or an object when the mock
decodes it into fields. A mock may add keys of its own.

### POST /_mock/state

Changes the fake device's state, as if a person had used the device itself.
The body is merged into `state`: objects merge key by key, and anything else
replaces the value. Answers `200` with the same document as `GET /_mock/state`.
A mock that pushes updates to the driver, such as a status notification,
sends them as the real device would after the change.

```json
{ "power": "standby", "player": { "status": "stopped" } }
```

### POST /_mock/advance

Moves the mock's clock forward, running whatever would have happened in that
time: timers expiring, tokens going stale, a playing track moving on. The
driver's clock isn't touched.

```json
{ "seconds": 600 }
```

Answers `200` with `{"time": "<the new time>"}`.

### POST /_mock/faults

Switches a named failure on or off.

```json
{ "name": "auth_expired", "enabled": true }
```

Answers `200` with `{"faults": [<names now on>]}`. A name the mock doesn't
have is a `400`, so a typo fails the scenario instead of passing it.

`GET /_mock/faults` lists what the mock offers:

```json
{
  "available": [
    { "name": "auth_expired", "description": "Every request answers 401 until a new token is issued." },
    { "name": "slow_replies", "description": "Replies take 8 seconds." },
    { "name": "drop_connection", "description": "Closes the connection after the next request." }
  ],
  "enabled": []
}
```

Name faults for what the driver sees, not how the mock does it, and cover the
failures the driver has to handle: expired credentials, timeouts, dropped
connections, malformed replies, rate limits, and firmware that answers
differently.

## From a scenario

```yaml
steps:
  - mock: { reset: true, state: { power: standby } }

  - name: Turn on
    call: { function: ReceivedFromProxy, args: [5001, "ON", {}] }
    expect:
      mock:
        received:
          - { method: POST, path: /v1/power, body: { on: true } }
        state: { power: "on" }

  - name: Token expires
    mock: { faults: { auth_expired: true }, advance: 1h }

  - name: Recovers after re-authenticating
    call: { function: ReceivedFromProxy, args: [5001, "OFF", {}] }
    expect:
      mock:
        received:
          - { path: /v1/token }
          - { path: /v1/power, body: { on: false } }
```

See [mock steps](scenarios.md#mock) and
[mock expectations](scenarios.md#mock-expectations) for the full syntax.
