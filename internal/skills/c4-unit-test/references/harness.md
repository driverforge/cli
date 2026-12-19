# Harness API

The calls a driver test uses most. The README that ships with the
`control4-harness` rock is the authority if anything here disagrees with the
installed version.

## Setting up

| Call | Does |
| --- | --- |
| `Harness.new(options)` | A fresh controller. `osVersion` overrides the OS (default: driver.xml's `<minimum_os_version>`, else 4.3.2); `project` seeds `rooms`, `devices` and project `properties`; `utcOffset` and `startTime` set the clock; `seed` fixes randomness; `methods` exposes only the named C4 methods, to test a driver on a controller without some APIs |
| `harness:Load(options)` | Adds a driver and runs init and late init. `driver` and `xml` are paths; `properties` overrides property defaults; `files` seeds files under aliases such as `C4Z` and `SANDBOX` |
| `harness:Mock("C4:Method", fn, since)` | Replaces one call for this test only. `fn(harness, driver, ...)` returns what the call returns. `since` optionally sets the first OS version the call exists on; by default it's the DriverWorks reference's |
| `spec/harness_ext.lua` | Loaded by every `Harness.new`. Returns `function(Harness)` that calls `Harness.Mock("C4:Method", fn, since)` for calls Harness lacks |

## Driving the driver

| Call | Fires |
| --- | --- |
| `harness:Proxy(binding):Send(command, params)` | ReceivedFromProxy, as the proxy would. Pass a device ID as the second argument to `Proxy` when several drivers use the binding |
| `driver:ExecuteCommand(command, params)` | ExecuteCommand |
| `driver:SetProperty(name, value)` | A property change and OnPropertyChanged |
| `driver:UIRequest(command, params)` | UIRequest |
| `driver:TestCondition(name, params)` | TestCondition |
| `harness:SetDeviceVariable(device, id, value)`, `harness:FireDeviceEvent(device, id)`, `harness:FireSystemEvent(id, device, data)` | What a driver subscribed to with the variable and event listeners |
| `harness:FireScheduleEntry(device, entry)` | An enabled schedule entry |

## The far ends

| Call | Plays |
| --- | --- |
| `harness:Http():Respond(match, response)`, `:Fail(match, failure)` | Answers or fails one matching request. `match` is a URL, `{url=, method=}` or a predicate; `response` has `code`, `headers`, `body` or `chunks`, and a `delay` in ms |
| `harness:Network(binding, port)` | A network binding: `:Connect()`, `:Disconnect()`, `:Send(data)` into the driver, `:Received()` for what the driver sent |
| `harness:TCPClient(host, port)`, `harness:TCPServer(port)` | Raw TCP peers: accept, refuse, send and drop |
| `harness:Serial(binding)` | A serial port |
| `harness:MQTT(clientId)` | A broker: accept or refuse, send messages, inspect subscriptions and publishes |
| `harness:Pending()` | Requests still waiting for a reply |

## Time and state

| Call | Does |
| --- | --- |
| `harness:AdvanceClock(ms)` | Moves time on, firing due timers and delivering delayed replies |
| `harness:SetDateTime(time)` | Moves the time of day without firing timers |
| `harness:Timers()` | The pending timers |
| `harness:SaveState()` | Saves `PersistData` and properties, as the controller does periodically |
| `harness:RestartHost()` | Reloads every driver as a controller restart does, from the last save |
| `driver:Update(options)` | Reloads the driver as an upgrade does |
| `driver:Remove()` | Removes it from the project |
| `harness:Bind(provider, output, consumer, input, class)`, `harness:Unbind(consumer, input)` | Changes connections |

## Checking what happened

| Call | Returns |
| --- | --- |
| `proxy:ReceivedCommands()`, `proxy:Received()` | Notifications the driver sent to the proxy: names only, or with parameters |
| `driver:Calls()` | Every C4 call with its arguments and time |
| `driver:Logs(level)`, `driver:Errors()` | Captured logs and callback errors |
| `driver:Properties()`, `driver:Persisted()`, `driver:Variables()` | Current properties, saved values and variables |
| `driver:Events()`, `driver:UIWrites()` | Events fired and data sent to the UI |
| `driver:ReadFile(alias, path)` | A file the driver wrote |
| `driver:ExpectError(pattern)`, `driver:Verify()` | Expect a callback error, then check it was raised |
