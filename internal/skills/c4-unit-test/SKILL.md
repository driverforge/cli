---
name: c4-unit-test
description: Write and run fast unit tests for Control4 driver code with busted and Harness, which answers the driver's C4 calls with mocked replies. Use when adding or changing driver behaviour, reproducing a bug before fixing it, or when a change needs tests before it can ship.
metadata:
  driverforge-cli: "{{cli_version}}"
---

# Unit tests with Harness

First read [references/driverforge-rules.md](references/driverforge-rules.md).
It applies throughout.

Harness (the `control4-harness` rock) answers the C4 calls a driver makes with
mocked replies, so driver code runs under plain busted in milliseconds. It is
not a controller and doesn't behave like one: anything that depends on how the
controller really behaves is checked on the dev controller with the
c4-controller skill. Harness's API is in [references/harness.md](references/harness.md).

## Setting up

Tests live in `spec/` and run with `busted` under Lua 5.1 or LuaJIT. If the
repo has no `spec/` folder yet:

1. Install Harness: `driverforge harness install`. If it says Lua, LuaRocks or
   a library is missing, run the install command it gives, then run it again.
   If the
   repo pins its test dependencies (a rockspec, a Makefile, CI config), add it
   there too, so CI installs the same version.
2. Create `spec/` with one `<area>_spec.lua` per part of the driver, such as
   `protocol_spec.lua` and `proxy_spec.lua`.
3. Run `busted` once on the empty suite to check the setup.

## The harness and the driver

`Harness.new()` is a fresh controller for each test, and `harness:Load(...)`
adds the driver, runs OnDriverInit and OnDriverLateInit, and returns it. Drive
the driver through the harness and the things around it, then check what
arrived:

```lua
local Harness = require("driverforge.harness")

describe("power", function()
  local harness, driver
  before_each(function()
    harness = Harness.new()
    driver = harness:Load({ driver = "driver.lua", xml = "driver.xml" })
  end)

  it("reports ON to the proxy when the device confirms", function()
    local proxy = harness:Proxy(5001)
    proxy:Send("ON", {})
    assert.same({ "STATE_CHANGED" }, proxy:ReceivedCommands())
  end)
end)
```

Harness runs on driver.xml's `<minimum_os_version>`, so a call newer than that fails the test, as it
would on that controller. Pass `osVersion` to `Harness.new` only to test a
runtime OS check on purpose.

An error that escapes a driver callback fails the test. When the test expects
one, call `driver:ExpectError(pattern)` before the callback and
`driver:Verify()` at the end.

## What a test covers

A test calls the driver the way the controller would, through a callback such
as ExecuteCommand, ReceivedFromProxy or OnPropertyChanged, and checks what the
driver did in return: the C4 calls it made (`driver:Calls()`), the proxy
notifications it sent, the logs and errors it raised, and the state it saved.
Test behaviour, not internals.

- One test per behaviour, named as a sentence: "a lost connection retries with
  backoff", not "test_reconnect".
- At least one test for every command, property, event and proxy message the
  driver handles.
- Failure paths count as behaviour: a refused command, a timeout, a malformed
  reply, a dropped connection. Harness's network and HTTP peers can fail,
  delay and drop on cue, so test them here rather than on a controller.
- For a bug, write the failing test first, see it fail, then fix the code.

## Timers, saved data and restarts

Harness keeps simple state for behaviour that depends on it:

- Timers fire only on `harness:AdvanceClock(ms)`, which also delivers delayed
  HTTP replies. `harness:SetDateTime(time)` moves the time of day without
  firing them. Never sleep in a test; advance the clock.
- `harness:RestartHost()` reloads every driver as a controller restart does.
  `PersistData` comes back as it was at the last `harness:SaveState()`, so call
  `SaveState` first to test a saved restart, and skip it to test a restart
  that lost unsaved changes.
- `driver:Update()` reloads the driver as an upgrade does, for testing
  migration of saved data from the previous version.
- Bindings hold across all of these; `harness:Bind` and `harness:Unbind`
  change them.

## Real values beat invented ones

When a test needs what a device, a service or the controller really sends, copy
a real payload from Anvil into the spec instead of inventing one: an event's
arguments from `driverforge events`, a logged response from `driverforge logs`,
or one entry whole with `driverforge get <id>`. Hand-written values test your
assumptions, not the device. Redact credentials, tokens and personal data
before they go into a fixture.

## When Harness lacks a call

The test fails with an error naming the call, in one of two forms:

- `C4:<Method> is in the DriverWorks reference, but Harness doesn't have a
  built-in mock for it yet`: the method exists, so mock it.
- `Harness can't find C4:<Method>`: it isn't documented and Harness has no
  built-in mock for it. Fix the name first if the message suggests one ("Did you mean
  …?"), or if the driver means a documented call. Mock an undocumented
  method only with evidence a controller has it, such as Snap One's own
  driver code calling it or the driver's telemetry from a controller, and say
  in the mock's comment what that evidence is.

Don't stub it inside a single test. Add it to the repo's Harness extension
file, `spec/harness_ext.lua`, so every test gets it:

```lua
return function(Harness)
  Harness.Mock("C4:GetZigbeeEUID", function(harness, driver)
    return "000D6F0000ABCDEF"
  end)
end
```

Look the call's reply up with `search_control4_docs` first, and make the mock
return what the docs say, not what makes the test pass.

A mock is available from the OS version the DriverWorks reference gives for
the call, as listed by `driverforge api-versions`; when the tests run on an
older OS the call is missing, as it would be on that controller. Pass a
third argument, the first OS version, only when the docs give none or the dev
controller showed a different one:
`Harness.Mock("C4:Method", fn, "3.3.0")`.

Then record the gap: in the plan file if the work has one (`.agent/plan.md`),
otherwise in your report, under "Harness gaps", with the call and whether its
behaviour was checked on the dev controller. To check it, log the call's real
return values from the driver, deploy, and read them with c4-controller.

## Sending gaps upstream

At the end of the work, if there are gaps, offer to send them to Harness.
Never open an issue or pull request without the person's yes: it is public and
goes out under their name.

- Check upstream first. If a newer Harness already has the call, upgrading the
  `control4-harness` rock is the fix.
- Only send calls whose behaviour was checked on the dev controller. A mock
  written to make one test pass is a guess.
- The change holds only the call's mocked reply and its own test. Nothing from
  the driver goes in; many driver repos are private.
- Offer an issue as the lighter option if they'd rather not open a pull
  request.

## Running

`busted` runs everything; `busted -o json` gives results you can parse, and
`busted spec/<file>_spec.lua` runs one file. Run it before every commit. A
failing test blocks the change: don't skip or weaken it to pass. After adding
or changing C4 calls, also run `driverforge build --dry-run`.
