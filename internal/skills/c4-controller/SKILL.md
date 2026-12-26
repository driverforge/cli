---
name: c4-controller
description: Develop, test and debug a Control4 driver on the dev controller with the driverforge CLI - deploy it or run it locally, trigger callbacks with driverforge call, set and replay or a scenario, and read its Anvil telemetry (logs, errors, events) as evidence. Use when changing a driver and checking the change worked, when a vendor API returns something different from its docs, when finding out which callbacks the Control4 runtime calls and with what arguments, when diagnosing a driver error, when checking startup behaviour, or when validating a driver before shipping.
metadata:
  driverforge-cli: "{{cli_version}}"
---

# Working on the dev controller

First read [references/driverforge-rules.md](references/driverforge-rules.md).
It applies throughout.

The driver runs on a Control4 controller, not here. Every callback the runtime
makes into the driver, every log line and every error reaches Driverforge, and
`driverforge logs|errors|events|get` reads them back. `driverforge call`, `set`
and `replay` make the driver's callbacks fire without anyone touching the
Control4 app, and `driverforge state` reads its properties and variables. Use
them to answer questions with evidence instead of guessing.

## 1. When to use

Developing, testing or debugging a Control4 driver in a Driverforge project (a repo
with `.driverforge/config.json`), and any question about what the driver, the
Control4 runtime or a vendor API actually does.

For anything this skill doesn't cover, read the Driverforge documentation index
for agents, https://docs.driverforge.com/llms.txt: it links every page as Markdown.

## 2. Preflight

Run these once per session, before the loop.

1. `driverforge --version`. This skill was installed by driverforge
   `{{cli_version}}`. If the version differs, the skill may name flags or codes
   that changed: tell the developer and suggest `driverforge upgrade` to
   refresh it, then continue.
2. `driverforge whoami` succeeds. If it fails with `auth_required`, ask the
   developer to run `driverforge login`. Never attempt a login yourself.
3. A device resolves: `driverforge device list` shows the controller, and
   `driverforge logs --tail 1` doesn't fail with `context_ambiguous` or
   `context_unresolved`. If it does, follow the error's `hint`.
4. The SDK is wired: `driverforge doctor` reports nothing missing. If it fails
   with `not_initialised`, the driver isn't set up: follow "Setting up a driver"
   in [references/instrumenting.md](references/instrumenting.md).

Before shipping, run `driverforge build --dry-run` and `driverforge fuzz`.

## 3. Jobs

Pick the job from the question you are answering. Each has a section in
[references/workflows.md](references/workflows.md).

| Job | The question | Observe with |
| --- | --- | --- |
| Discover vendor API behaviour | What does this API actually return? | A log of the raw response at receipt, read with `logs --until-match` |
| Discover runtime behaviour | Which callbacks fire after a UI action, with what arguments, in what order? | `events` — every callback is recorded automatically |
| Verify a change | Did my edit do what I intended? | The same trigger on the new version, compared with `--version <previous>` |
| Diagnose a failure | Why did this error occur? | `errors`, or `get <ref>` for a quoted reference like `POOL-PUMP-4F2A9C1B`; then `logs --correlation-id <id>` |
| Run a flow | Does this multi-step flow behave? | `driverforge scenario run <file>` |
| Validate before shipping | Does every scenario pass, with no new errors, and do `driverforge build --dry-run` and `driverforge fuzz` pass? | `driverforge scenario run` over `scenarios/`, then `errors --version <n>`, `build --dry-run` and `fuzz` |
| Understand timing and order | What happens when, and how long does it take? | `timestamp`, `duration_ms` and `correlation_id` across entries |
| Verify startup behaviour | What does the driver do when it loads? | `events --name OnDriverLateInit` and the logs inside it, right after deploy |

## 4. The core loop

1. **Decide what to observe.** State the question. Callbacks and their arguments
   are already recorded as events, so runtime questions need no code change. For
   anything else, add a log line at the point that answers it — for a vendor API,
   the raw response before parsing. See [references/instrumenting.md](references/instrumenting.md).
2. **Get the code onto the controller.**
   - `driverforge deploy` to check the real thing. Keep `version` from its
     result: each deploy gets a new driver version, and every read in this loop
     passes it as `--version <n>`. Other developers can deploy to the same
     controller, so read your version explicitly rather than "whatever is
     running". `state` must be `confirmed`; `confirmed_with_errors` means the
     driver's init threw — read `driverforge errors --version <n>` before
     anything else.
   - **A driver's first deploy.** If the driver isn't in the controller's
     project yet, deploy adds it: pass `--location <room>` (a room name, a
     path such as `Home/Main/Kitchen`, or an id), and optionally
     `--name <name>` and `--properties '{"Name": "value"}'`. Without
     `--location` deploy fails with `input_required`; `details.locations`
     lists the rooms. Pick one and re-run. The flags do nothing once the
     driver is in the project.
   - `driverforge sync` is faster but keeps the version and does **not** re-run
     OnDriverInit or OnDriverLateInit; after a sync, scope reads with
     `--since <marker>` as well.
   - `driverforge run` while iterating on a handler: your Lua runs on this
     machine, the controller carries out its C4 calls, and a saved file takes
     effect on the next trigger with no build or deploy. It runs until stopped,
     so start it in the background, and finish with `driverforge deploy`, which
     puts your driver back in place of the stub `run` installs.
3. **Trigger.** Cause the activity you want to see — see Triggering below.
   Fire it yourself with `driverforge call`, `set` or `replay` whenever the
   question allows, or `driverforge scenario run <file>` for a multi-step
   flow.
4. **Read.** Block until the evidence arrives instead of sleeping and polling:

   ```sh
   driverforge logs --version <n> --until-match '<regex>' --timeout 30s
   driverforge errors --version <n>
   ```

5. **Compare** what happened with what you expected: the real payload against the
   parser's assumptions, the callbacks that fired against the ones the code
   handles, this version's entries against the previous version's.
6. **Adjust and repeat.** Edit, redeploy (a new version), read again. Stop when the
   question is answered, then remove or lower the temporary logging.

## 5. Triggering

Know who or what causes the activity before you wait for it. Details and the
discovery order are in [references/triggering.md](references/triggering.md).

| Trigger | Examples | What you do |
| --- | --- | --- |
| Driver-initiated | Reload on deploy (OnDriverInit, OnDriverLateInit), timers, polling | Deploy and read |
| A command or proxy message | An action button, a programming command, a proxy command such as `ON` | `driverforge call ExecuteCommand '["<command>",{…}]'`, or `call ReceivedFromProxy '[<binding>,"<command>",{…}]'` |
| Any other callback or driver function | `UIRequest`, `OnTimerExpired`, a function the driver defines | `driverforge call <function> '[<arguments>]'` |
| A property change | Changing a setting in Composer | `driverforge set --property <name> <value>` |
| A connection's address | Changing an address in Composer's Connections tab | `driverforge set --connection <name> <address>` |
| A callback seen before | Any captured event, such as the one that raised an error | `driverforge replay <traceId>`: `--preview`, then `--confirm` |
| Something only a person can do | A physical keypad, the Control4 app's own UI, a Navigator | The handshake below |
| Vendor-initiated | The device or its cloud pushes an update | Cause it from the vendor side if you can, otherwise ask the developer |

`call`, `set` and `state` reach the project's driver, as deploy installed it
(pass `-c <name>` for a configuration's build), and its one instance; pass
`--driver <file>.c4z --driver-id <id>` for any other. They work the same while
`driverforge run` is up: the call runs your local code. `call` and `set`
return the `traceId` the callback is recorded under: wait on it with
`driverforge events --version <n> --correlation-id <traceId> --min-events 1 --timeout 30s`.
`driverforge state` reads the driver's properties and variables, so read it
before and after a trigger to see what changed.

Look for the project's usual trigger first (README, notes, project config). If it
isn't written down, ask the developer once, and suggest they record it.

**Handshake for a person-triggered action**

1. Record a marker: `date -u +%Y-%m-%dT%H:%M:%SZ`.
2. Tell the developer exactly what to do and that you are waiting. Never ask them
   to paste logs.
3. Wait once, scoped by the marker:
   `driverforge events --version <n> --since <marker> --min-events 1 --timeout 60s`,
   or `--until-match '<regex>'` when you know the entry to expect.
4. Read the entries oldest first and report the sequence as observed.

Once a person has triggered it, the event is captured: `driverforge replay`
can fire it again on the next version without asking them twice.

## Scenarios

A scenario is a YAML file in `scenarios/` that calls the driver's functions,
sets properties, waits, drives a device mock, and checks the driver's status,
result, logs, errors, events, state and what the mock received at each step.
`driverforge scenario run` runs every file in `scenarios/`, or the files
named, against whatever is on the controller: deploy first, or keep
`driverforge run` up to exercise local code. It runs against the project's
driver on the selected controller; `.driverforge/test.json` names the device
mocks.

To make one, ask the person to go through the flow once in the Control4 app,
then `driverforge scenario record --since 10m -o scenarios/<name>.yaml`. The
result is a draft: turn values that change between runs into variables, and
add the expectations that make it a test. Format, results and recording:
[references/scenarios.md](references/scenarios.md).

## 6. Reading results

The JSON document from `logs`, `errors` and `events` has these fields that matter:

- `scope` — the org, project, `device` and `version` actually read. Check it every
  time; a wrong scope reads cleanly and silently.
- `entries[]` — oldest first. A log's text is `message`; its `payload` is
  `{"args", "argsTruncated"}` when it logged a table, otherwise null; an event's `payload` is `{"args", "result"}`; an error's is
  `{"type", "stacktrace", "args", "lastLog"}`. Every entry has `driver_version`
  and `correlation_id`.
- `warnings[]` — each has a stable `code`.
- `wait` — present when the read waited: `satisfied`, `reason`, `elapsed_ms`.

Full shapes: [references/output-shapes.md](references/output-shapes.md). Flags:
[references/commands.md](references/commands.md).

## 7. Decision table

Branch on the exit status and `error.code`, never on message text.

| Signal | Meaning | What you do |
| --- | --- | --- |
| Exit 3, `wait.satisfied: false` | Nothing matched before `--timeout` | Check the trigger fired and `scope.version` is your deploy's version. Run `driverforge logs --version latest --tail 1`: a higher `scope.version` means someone deployed over yours. Don't just wait longer and don't edit the parser |
| Exit 0, warning `no_entries` | Nothing for this scope yet | Re-run with `--until-match` and `--timeout 30s`. Still empty: treat it as setup, not code (below) |
| Warning `device_not_reporting`, or `wait_timeout` with `details.device_not_reporting` | The controller hasn't reported for over 5 minutes (`details.last_seen_at`) | Stop: nothing about the driver can be learned. Tell the developer the controller or its Anvil agent is down and when it was last seen; ask them to check it. Don't wait longer or edit code |
| `no_entries` for every version, or deploy `state` `unconfirmed` | No telemetry from the device | Stop editing code. Run `driverforge device capabilities` and `driverforge doctor`; ask the developer to check the Anvil agent is installed and authenticated on the controller |
| Error `input_required` from deploy, `details.flag` = `location` | The driver isn't in the project yet | Choose a room from `details.locations` (one the developer named, or ask) and re-run deploy with `--location <path>` |
| Error `context_ambiguous` or `context_unresolved` | No single org, project or device | Follow `hint`; `details.candidates` lists the choices. Usually `driverforge device select` or `--device` |
| Warning `payload_truncated` | A message or payload was cut at `--max-payload-bytes` | Run the `command` listed in `details.entries[]` (`driverforge get <id>`). Never reason from the partial payload |
| Warning `retention_clamped` | `--since` reached past the plan's retention | Older entries are gone; don't treat their absence as evidence |
| Exit 4, `auth_required` | Not signed in | Ask the developer to run `driverforge login`. Never attempt an interactive login |
| Exit 6, `rate_limited` | Too many requests | Wait `details.retry_after_ms`, then narrow the query. Don't loop |
| Exit 2, `usage_error` | A bad flag or value | Fix the invocation from `hint`; don't retry unchanged |
| `scenario run` exits 1 with `scenario_failed` | A step's expectation didn't hold | Read the failed step's `checks[]`, `expected` against `actual`, then `driverforge get <trace_id>`. Fix the driver, not the scenario, unless the scenario is wrong |
| `scenario_invalid` | A scenario file doesn't parse or validate | Fix the file from `message`; unknown keys are errors |
| `call`, `set` or `state` fails with `not_installed` | No driver with that file and instance ID on the controller | Deploy the driver, or check `--driver` and `--driver-id` name the same installed driver (see references/triggering.md) |

## 8. Large payloads

- Entries are capped at `--max-payload-bytes` (64 KiB by default); a cut entry has
  `truncated` set and appears in the `payload_truncated` warning.
- `driverforge get <id>` fetches one entry whole.
- Keep context small: select fields with `jq` (`jq '.entries[] | {timestamp, name, message}'`)
  and write bulky output to a file instead of printing whole payloads repeatedly.

## 9. Instrumenting

What the SDK records on its own, and how to add the log line a question needs:
[references/instrumenting.md](references/instrumenting.md).

## Habits

- Scope every read with `--version <n>`, the version your deploy returned, and
  check `scope`.
- When a person triggers the action, pass `--since <marker>`.
- One blocking `--until-match` or `--min-events` call beats sleeping and re-polling.
- Fire the trigger yourself with `call`, `set` or `replay` before asking a person.
- Compare across a change with an explicit `--version <previous>`.
- Never guess payload structure or event order when a read can show it.
- An empty result is not success. Find out why it's empty.
- Remove or lower temporary debug logging when the job is done.

Worked sessions: [examples/undocumented-wrapper.md](examples/undocumented-wrapper.md),
[examples/runtime-event-sequence.md](examples/runtime-event-sequence.md),
[examples/verify-a-change.md](examples/verify-a-change.md).
