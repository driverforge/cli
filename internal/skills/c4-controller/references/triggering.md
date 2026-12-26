# Triggering

The loop only works if you know what causes the activity you want to observe.

## Find the project's trigger

1. Look in the driver repo: the README, any notes for agents (`AGENTS.md`,
   `CLAUDE.md`), and comments near the handler.
2. Check whether startup can answer the question. Deploying reloads the driver,
   so anything OnDriverInit or OnDriverLateInit does — fetching defaults from a
   vendor API, opening a connection, starting a polling timer — happens without
   anyone's help.
3. Check whether `call`, `set` or `replay` can fire it (below).
4. If none of these answers it, ask the developer once what causes the action,
   and suggest they write it down in the repo so the next session doesn't ask.

## Triggers

| Trigger | Examples | What you do |
| --- | --- | --- |
| Driver-initiated | Reload on deploy, timers, polling | `driverforge deploy` and read. No person needed |
| A command | An action in driver.xml, a programming command | `driverforge call ExecuteCommand '["<command>",{<params>}]'` |
| A proxy message | A proxy command such as `ON` or `SET_LEVEL` arriving on a binding | `driverforge call ReceivedFromProxy '[<binding>,"<command>",{<params>}]'` |
| Any other callback or driver function | `UIRequest`, `OnTimerExpired`, `OnBindingChanged`, a function the driver defines | `driverforge call <function> '[<arguments>]'`, the arguments as Control4 would pass them |
| A property change | A setting changed in Composer | `driverforge set --property <name> <value>` |
| A connection's address | An address changed in Composer's Connections tab | `driverforge set --connection <name> <address>`. It lasts until the address is changed in Composer |
| A callback already captured | Anything recorded as an event, including one a person triggered | `driverforge replay <traceId> --preview`, then `--confirm` |
| Only a person can do it | A physical keypad, the Control4 app's own UI, a Navigator | The handshake below |
| Vendor-initiated | The device or its cloud pushes an update | Cause it from the vendor side if you can (its app, its API); otherwise ask the developer |

Look the command, its parameters and the proxy's binding up before calling:
the actions and properties are in driver.xml, and the proxy's commands are in
its proxy guide, through `search_control4_docs`.

## Firing it yourself

`call`, `set` and `state` reach the project's driver as deploy installed it
(add `-c <name>` for a configuration's build) and its one instance. For another
driver, or one of several instances, pass `--driver` (its `.c4z` filename, the
`driver` field of any telemetry entry) and `--driver-id` (the instance's
Control4 device ID, from `instances` in a `driverforge deploy` result or
`deviceId` from `driverforge replay <traceId> --preview`).

```sh
driverforge state > before.json
driverforge call ReceivedFromProxy '[5001,"SET_LEVEL",{"LEVEL":"50"}]' > sent.json
TRACE=$(jq -r .traceId sent.json)
driverforge events --version <n> --correlation-id "$TRACE" --min-events 1 --timeout 30s
driverforge state > after.json
```

The `traceId` is the callback's: its event's `id`, and the `correlation_id`
of every log and error it raised. `call` and `set` return once the agent
accepts the request, so wait on the event rather than reading straight away.

`replay` repeats any captured callback with its captured arguments, on the
controller and driver instance that recorded it, against whatever version is
installed now. Preview first; `--confirm` runs it for real. To vary the
arguments, edit `defaults` from the preview and pass the object with
`--invocation`. Use it to repeat a person's action on each new version
without asking them again.

Replayed and sent callbacks have real effects: a command reaches the real
device, if one is connected. Stay on the dev controller.

## Handshake for a person-triggered action

1. Record a marker before asking:

   ```sh
   date -u +%Y-%m-%dT%H:%M:%SZ
   ```

2. Tell the developer the exact action — which room, which device, which button —
   and that you are waiting for it. Never ask them to paste logs afterwards; you
   read them yourself.
3. Run one bounded wait scoped by the marker:

   ```sh
   # when you know the entry to expect
   driverforge logs --version <n> --since <marker> --until-match '<regex>' --timeout 60s
   # when exploring
   driverforge events --version <n> --since <marker> --min-events 1 --timeout 60s
   ```

   `--follow --timeout 60s` streams everything in the window when you can't name a
   stop condition.
4. Read the entries oldest first and report the sequence as observed.

If the wait exits 3, ask whether the action was done before waiting again. Don't
widen the window or change the code first.
