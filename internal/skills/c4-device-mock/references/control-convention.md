# The mock control convention

Every device mock serves these endpoints, so a scenario can reset, read,
change, age and break any mock the same way. All bodies are JSON
(`Content-Type: application/json`). A failure answers with a 4xx or 5xx
status and `{"error": "what went wrong"}`.

## POST /_mock/reset

Puts the mock back as it started: its starting state, no requests recorded,
no faults on, and its clock at the real time. Answers `204 No Content`, or
`200` with the same document as `GET /_mock/state`.

## GET /_mock/state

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
| `state` | The fake device's state, as an object. Its shape is the mock's own |
| `requests` | Every request received since the last reset, oldest first. Only appended to, and only a reset clears it: scenarios rely on that to tell which requests came after a step |
| `time` | The mock's clock, as an RFC 3339 time |
| `faults` | The names of the faults that are on |

Each HTTP request records `at`, `method`, `path`, `query` (names to values),
`headers` (optional, with credentials removed) and `body` (JSON when it
parses, text otherwise). For any other protocol: `at` and `message`, the
message as text, or an object when the mock decodes it into fields. A mock
may add keys of its own.

## POST /_mock/state

Merges the body into `state`, as if a person had used the device itself:
objects merge key by key, and anything else replaces the value. Answers `200`
with the same document as `GET /_mock/state`. If the real device would push
an update to the driver after that change, the mock pushes it too.

```json
{ "power": "standby", "player": { "status": "stopped" } }
```

## POST /_mock/advance

Moves the mock's clock forward, running whatever would have happened in that
time: timers expiring, tokens going stale, a playing track moving on. The
driver's clock isn't touched.

```json
{ "seconds": 600 }
```

Answers `200` with `{"time": "<the new time>"}`.

## POST /_mock/faults

Switches a named failure on or off.

```json
{ "name": "auth_expired", "enabled": true }
```

Answers `200` with `{"faults": [<the names now on>]}`. A name the mock
doesn't offer is a `400`, so a typo fails the scenario instead of passing it.

## GET /_mock/faults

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

## Security

The control endpoints don't authenticate: a mock is a development tool on a
private network, and must not be exposed beyond it. Never record real
credentials in `requests`; strip them from `headers` and bodies.
