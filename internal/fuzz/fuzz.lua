-- Seeded fault-injection runs for a Control4 driver under Harness.
--
-- Usage: lua fuzz.lua <input.json>
-- The input names the driver, its driver.xml, the seeds to run, the steps per
-- run and the proxy rules (format 1). One JSON document goes to stdout.

local okJSON, json = pcall(require, "dkjson")
if not okJSON then
  io.write('{"setup_error":"harness_missing","message":"dkjson is not installed"}\n')
  os.exit(0)
end
local okHarness, Harness = pcall(require, "driverforge.harness")
if not okHarness then
  io.write(json.encode({ setup_error = "harness_missing", message = tostring(Harness) }), "\n")
  os.exit(0)
end

local function readAll(path)
  local file = assert(io.open(path, "rb"))
  local data = file:read("*a")
  file:close()
  return data
end

local input = assert(json.decode(readAll(assert(arg[1], "usage: fuzz.lua input.json"))))

local SETTLE_MS = 10 * 60 * 1000
local TIMER_SLACK = 5
-- RUNAWAY_TIMERS is past any timer count a working driver keeps. A driver
-- whose timers multiply passes it within seconds of virtual time, and the run
-- stops there rather than spending minutes firing them.
local RUNAWAY_TIMERS = 500
-- DIGITAL_MEDIA is the device ID the Digital Media driver has in a fuzz run.
local DIGITAL_MEDIA = 100002

local function normalize(name)
  return (tostring(name):upper():gsub("[%s_%-]+", "_"))
end

local function rulesByProxy()
  local byProxy = {}
  for _, rules in ipairs(input.rules or {}) do
    byProxy[rules.proxy] = rules
    for _, alias in ipairs(rules.aliases or {}) do
      byProxy[alias] = rules
    end
  end
  return byProxy
end

local function findNotification(rules, name)
  for _, notification in ipairs(rules.notifications or {}) do
    if normalize(notification.name) == normalize(name) then
      return notification
    end
    for _, alias in ipairs(notification.aliases or {}) do
      if normalize(alias) == normalize(name) then
        return notification
      end
    end
  end
end

local Run = {}
Run.__index = Run

function Run.new(seed)
  return setmetatable({
    seed = seed, failures = {}, warnings = {}, step = 0, trace = {},
    -- stats says what the run did, so a run that sent nothing doesn't
    -- look like one that tested everything.
    stats = { started = false, commands = {}, http = 0, connections = 0, clock = 0, programming = {} },
  }, Run)
end

function Run:random(n)
  -- 1..n from Harness's seeded generator, so a seed replays exactly.
  return 1 + math.floor(self.harness:random() * n)
end

function Run:pick(list)
  if #list == 0 then
    return nil
  end
  return list[self:random(#list)]
end

function Run:fail(code, message, extra)
  local finding = { code = code, message = message, step = self.step }
  for k, v in pairs(extra or {}) do
    finding[k] = v
  end
  self.failures[#self.failures + 1] = finding
  self:note("✗ " .. message)
end

-- seconds renders a clock move the way a person says it.
local function seconds(ms)
  if ms < 1000 then
    return ms .. " ms"
  elseif ms < 60000 then
    return (ms / 1000) .. " s"
  end
  return (ms / 60000) .. " min"
end

function Run:warn(code, message, extra)
  local finding = { code = code, message = message, step = self.step }
  for k, v in pairs(extra or {}) do
    finding[k] = v
  end
  self.warnings[#self.warnings + 1] = finding
end

function Run:note(text)
  self.trace[#self.trace + 1] = string.format("%d: %s", self.step, text)
end

-- guard calls fn, recording an error that escapes the driver.
function Run:guard(what, fn)
  local before = #self.driver:Errors()
  local ok, failure = pcall(fn)
  local errors = self.driver:Errors()
  for i = before + 1, #errors do
    self:fail("fuzz_driver_error", string.format("%s raised: %s", errors[i].callback, errors[i].message),
      { callback = errors[i].callback, during = what })
  end
  if not ok and #errors == before then
    self:fail("fuzz_driver_error", string.format("%s failed: %s", what, tostring(failure)), { during = what })
  end
  return ok
end

local function garbage(run)
  local shapes = {
    function() return "" end,
    function() return '{"' end,
    function() return "<?xml version=\"1.0\"?><" end,
    function() return "null" end,
    function()
      local bytes = {}
      for i = 1, run:random(64) do
        bytes[i] = string.char(run:random(256) - 1)
      end
      return table.concat(bytes)
    end,
  }
  return run:pick(shapes)()
end

local function paramValue(run, param)
  local kind = (param.type or ""):upper()
  if kind == "INT" or kind == "INTEGER" or kind == "NUMBER" or kind == "FLOAT" then
    return tostring(run:pick({ 0, 1, 50, 99, 100, -1, 65535 }))
  elseif kind == "BOOL" or kind == "BOOLEAN" then
    return run:pick({ "True", "False", "true", "false" })
  end
  return run:pick({ "", "0", "1", "ON", "OFF", "test", garbage(run) })
end

-- The driver's own programming surface, from its driver.xml: the actions,
-- commands, properties and conditionals a dealer or Composer programming can
-- reach. Each entry keeps what values it takes, so fuzzing sends values the
-- UI could send as well as ones it couldn't.
local function children(node, name)
  local list = {}
  for _, child in ipairs(node and node.ChildNodes or {}) do
    if child.Name == name then
      list[#list + 1] = child
    end
  end
  return list
end

local function valueSpec(xml, node)
  local items = {}
  for _, item in ipairs(children(xml.child(node, "items"), "item")) do
    items[#items + 1] = item.Value
  end
  return {
    kind = (xml.text(node, "type") or "STRING"):upper(),
    items = items,
    min = tonumber(xml.text(node, "minimum")),
    max = tonumber(xml.text(node, "maximum")),
  }
end

local function driverSurface(path)
  local surface = { actions = {}, commands = {}, properties = {}, conditionals = {} }
  local okXML, xml = pcall(require, "driverforge.harness.xml")
  local okRead, values = pcall(require, "driverforge.harness.values")
  if not (path and okXML and okRead) then
    return surface
  end
  local okParse, root = pcall(function() return xml.parse(values.read(path)) end)
  if not okParse or not root then
    return surface
  end
  local config = xml.child(root, "config")
  for _, action in ipairs(children(xml.child(config, "actions"), "action")) do
    local name = xml.text(action, "command")
    if name then
      surface.actions[#surface.actions + 1] = name
    end
  end
  for _, command in ipairs(children(xml.child(config, "commands"), "command")) do
    local name = xml.text(command, "name")
    if name then
      local params = {}
      for _, param in ipairs(children(xml.child(command, "params"), "param")) do
        local spec = valueSpec(xml, param)
        spec.name = xml.text(param, "name")
        if spec.name then
          params[#params + 1] = spec
        end
      end
      surface.commands[#surface.commands + 1] = { name = name, params = params }
    end
  end
  for _, property in ipairs(children(xml.child(config, "properties"), "property")) do
    local spec = valueSpec(xml, property)
    spec.name = xml.text(property, "name")
    local readonly = (xml.text(property, "readonly") or ""):lower() == "true"
    if spec.name and not readonly and spec.kind ~= "LABEL" then
      surface.properties[#surface.properties + 1] = spec
    end
  end
  for _, conditional in ipairs(children(xml.child(root, "conditionals"), "conditional")) do
    local spec = valueSpec(xml, conditional)
    spec.name = xml.text(conditional, "name")
    if spec.name then
      surface.conditionals[#surface.conditionals + 1] = spec
    end
  end
  return surface
end

-- specValue picks a value for a driver.xml parameter or property: mostly one
-- the UI offers, sometimes one at or past its edges.
local function specValue(run, spec)
  if #spec.items > 0 and run:random(4) > 1 then
    return run:pick(spec.items)
  end
  if spec.min and spec.max then
    local value = run:pick({ spec.min, spec.max, math.floor((spec.min + spec.max) / 2), spec.min - 1, spec.max + 1 })
    return tostring(value)
  end
  if spec.kind:find("INTEGER", 1, true) or spec.kind:find("FLOAT", 1, true) or spec.kind == "NUMBER" then
    return tostring(run:pick({ 0, 1, -1, 100, 65535 }))
  end
  if spec.kind == "DEVICE_SELECTOR" or spec.kind == "ROOM" or spec.kind == "DEVICE" then
    return tostring(run:pick({ DIGITAL_MEDIA, 10, 0, 999999 }))
  end
  return run:pick({ "", "0", "on", "test", "a much longer value than anyone types into a property box", garbage(run) })
end

function Run:proxies()
  local list = {}
  for id, binding in pairs(self.driver.device.bindings or {}) do
    if binding.kind == "PROXY" then
      local rules = self.byProxy[binding.proxyName]
      list[#list + 1] = { id = id, name = binding.proxyName, rules = rules }
    end
  end
  table.sort(list, function(a, b) return a.id < b.id end)
  return list
end

function Run:sendCommand()
  local candidates = {}
  for _, proxy in ipairs(self.proxyList) do
    for _, command in ipairs(proxy.rules and proxy.rules.commands or {}) do
      candidates[#candidates + 1] = { proxy = proxy, command = command }
    end
  end
  local choice = self:pick(candidates)
  if not choice then
    return false
  end
  local params = {}
  for _, param in ipairs(choice.command.params or {}) do
    if param.required or self:random(2) == 1 then
      params[param.name] = paramValue(self, param)
    end
  end
  self:note("sent " .. choice.command.name .. " to the " .. choice.proxy.name .. " proxy")
  self.stats.commands[#self.stats.commands + 1] = choice.command.name
  self.commands[#self.commands + 1] = {
    name = choice.command.name, proxy = choice.proxy.name, step = self.step,
    sentAt = self:notificationCount(), logsAt = #self.driver:Logs(),
  }
  self:guard("ReceivedFromProxy " .. choice.command.name, function()
    self.harness:Proxy(choice.proxy.id, self.driver.id):Send(choice.command.name, params)
  end)
  return true
end

function Run:notificationCount()
  local count = 0
  for _, proxy in ipairs(self.proxyList) do
    count = count + #self.harness:Proxy(proxy.id, self.driver.id):Received()
  end
  return count
end

function Run:advance()
  local ms = self:pick({ 0, 100, 1000, 5000, 30000, 120000 })
  self:note("moved the clock " .. seconds(ms))
  self.stats.clock = self.stats.clock + 1
  self:tick(ms)
  return true
end

-- tick moves the clock a second at a time, so timers that multiply are caught
-- while there are still few enough to count.
function Run:tick(ms)
  local left = ms
  repeat
    local step = math.min(left, 1000)
    self:guard("timers", function() self.harness:AdvanceClock(step) end)
    left = left - step
  until left <= 0 or self:runaway()
end

-- runaway stops the run once the driver's timers have multiplied past any
-- count a working driver keeps.
function Run:runaway()
  if self.stopped then
    return true
  end
  local timers = #self.harness:Timers()
  if timers <= RUNAWAY_TIMERS then
    return false
  end
  self.stopped = true
  local when = "by step " .. self.step
  if self.step == 0 then
    when = "during start-up"
  elseif self.step > (input.steps or 50) then
    when = "once the faults stopped"
  end
  self:fail("fuzz_timers_piling",
    string.format("%d timers were pending %s and still multiplying, so the run stopped there", timers, when),
    { timers = timers, baseline = self.baseline })
  return true
end

local HTTP_FAULTS = { "drop", "fail", "garble", "error", "delay", "empty" }

function Run:answerHTTP()
  local http = self.harness:Http()
  local pending = http:pending()
  local request = self:pick(pending)
  if not request then
    return false
  end
  local ticket = request.ticket
  local match = function(meta) return meta.ticket == ticket end
  local fault = self:pick(HTTP_FAULTS)
  local what = tostring(request.method) .. " " .. tostring(request.url)
  local status, delay, body = 200, 0, ""
  if fault == "garble" or fault == "error" or fault == "delay" then
    body = garbage(self)
  end
  if fault == "error" then
    status = self:pick({ 400, 401, 404, 500, 503 })
  elseif fault == "delay" then
    delay = self:pick({ 1000, 10000, 60000 })
  elseif fault == "empty" then
    status = 204
  end
  local story = {
    drop = "left " .. what .. " unanswered",
    fail = "failed " .. what .. ": connection reset",
    garble = "answered " .. what .. " with garbage",
    error = "answered " .. what .. " with HTTP " .. status,
    delay = "answered " .. what .. " " .. seconds(delay) .. " late, with garbage",
    empty = "answered " .. what .. " with HTTP 204 and no body",
  }
  self:note(story[fault])
  self.stats.http = self.stats.http + 1
  self:guard("HTTP " .. fault, function()
    if fault == "fail" then
      http:Fail(match, { message = "connection reset" })
    elseif fault == "garble" or fault == "error" then
      http:Respond(match, { code = status, body = body })
    elseif fault == "delay" then
      http:Respond(match, { code = status, body = body, delay = delay })
    elseif fault == "empty" then
      http:Respond(match, { code = status, body = body })
    end
  end)
  return true
end

-- Network endpoints the driver asked for, through Harness's internal table:
-- there is no public list of them.
function Run:endpoints()
  local list = {}
  local byBinding = self.harness.network and self.harness.network.endpoints and
    self.harness.network.endpoints[self.driver.id] or {}
  for _, ports in pairs(byBinding) do
    for _, endpoint in pairs(ports) do
      list[#list + 1] = endpoint
    end
  end
  table.sort(list, function(a, b)
    return a.binding < b.binding or (a.binding == b.binding and a.port < b.port)
  end)
  return list
end

function Run:network()
  local endpoint = self:pick(self:endpoints())
  if not endpoint then
    return false
  end
  local action = self:pick({ "connect", "disconnect", "garble" })
  local where = "connection " .. endpoint.binding .. " port " .. endpoint.port
  self:note(({ connect = "brought up ", disconnect = "dropped ", garble = "sent garbage on " })[action] .. where)
  self.stats.connections = self.stats.connections + 1
  self:guard("network " .. action, function()
    if action == "connect" then
      endpoint:Connect()
    elseif action == "disconnect" then
      endpoint:Disconnect()
    elseif endpoint.online then
      endpoint:Send(garbage(self))
    end
  end)
  return true
end

function Run:tcp()
  local clients = {}
  for _, entry in ipairs(self.harness:Pending()) do
    if entry.kind == "TCPConnect" or entry.kind == "TCPRead" then
      clients[#clients + 1] = entry
    end
  end
  local entry = self:pick(clients)
  if not entry then
    return false
  end
  local action = entry.kind == "TCPConnect" and self:pick({ "refuse", "connect" }) or self:pick({ "drop", "garble" })
  local where = tostring(entry.host) .. ":" .. tostring(entry.port)
  self:note(({ refuse = "refused the connection to ", connect = "accepted the connection to ",
    drop = "reset the connection to ", garble = "sent garbage from " })[action] .. where)
  self.stats.connections = self.stats.connections + 1
  self:guard("tcp " .. action, function()
    local peer = self.harness:TCPClient(entry.host, entry.port, self.driver.id)
    if action == "refuse" then
      peer:Refuse()
    elseif action == "connect" then
      peer:Connect()
    elseif action == "drop" then
      peer:Drop(104, "connection reset by peer")
    else
      peer:Send(garbage(self))
    end
  end)
  return true
end

-- programming drives the driver the way a dealer or Composer programming
-- does: an action button, a command, a property change or a conditional.
function Run:programming()
  local surface = self.surface
  local kinds = {}
  for _, kind in ipairs({ "actions", "commands", "properties", "conditionals" }) do
    if #surface[kind] > 0 then
      kinds[#kinds + 1] = kind
    end
  end
  local kind = self:pick(kinds)
  if not kind then
    return false
  end
  local entry = self:pick(surface[kind])
  local record = function(label)
    self.stats.programming[#self.stats.programming + 1] = label
  end
  if kind == "actions" then
    self:note("pressed the " .. entry .. " action")
    record("action " .. entry)
    self:guard("ExecuteCommand LUA_ACTION " .. entry, function()
      self.driver:ExecuteCommand("LUA_ACTION", { ACTION = entry })
    end)
  elseif kind == "commands" then
    local params = {}
    for _, param in ipairs(entry.params) do
      if self:random(5) > 1 then
        params[param.name] = specValue(self, param)
      end
    end
    self:note("ran the " .. entry.name .. " command from programming")
    record("command " .. entry.name)
    self:guard("ExecuteCommand " .. entry.name, function()
      self.driver:ExecuteCommand(entry.name, params)
    end)
  elseif kind == "properties" then
    local value = specValue(self, entry)
    self:note(string.format("set the %s property to %q", entry.name, value))
    record("property " .. entry.name)
    self:guard("OnPropertyChanged " .. entry.name, function()
      self.driver:SetProperty(entry.name, value)
    end)
  else
    local params = {}
    if entry.kind ~= "SIMPLE" and entry.kind ~= "BOOL" then
      local logic = { "EQUAL", "NOT_EQUAL" }
      if entry.kind == "NUMBER" then
        logic = { "EQUAL", "NOT_EQUAL", "LESS_THAN", "LESS_THAN_OR_EQUAL", "GREATER_THAN", "GREATER_THAN_OR_EQUAL" }
      end
      params = { LOGIC = self:pick(logic), VALUE = specValue(self, entry) }
    end
    self:note("tested the " .. entry.name .. " conditional")
    record("conditional " .. entry.name)
    local result
    self:guard("TestCondition " .. entry.name, function()
      result = self.driver:TestCondition(entry.name, params)
    end)
    if self.driver:Global("TestCondition") and type(result) ~= "boolean" and not self.conditionWarned then
      self.conditionWarned = true
      self.warnings[#self.warnings + 1] = {
        code = "fuzz_condition_not_boolean", step = self.step, name = entry.name,
        message = string.format("TestCondition returned %s for %s; Director expects true or false", type(result), entry.name),
      }
    end
  end
  return true
end

-- settle fails every outstanding request and lets the timers run, so the
-- driver reaches the state it rests in after the faults stop.
function Run:settle()
  local http = self.harness:Http()
  for _ = 1, 20 do
    local pending = http:pending()
    if #pending == 0 then
      break
    end
    for _, request in ipairs(pending) do
      local ticket = request.ticket
      self:guard("HTTP fail", function()
        http:Fail(function(meta) return meta.ticket == ticket end, { message = "connection reset" })
      end)
      if self:runaway() then
        return
      end
    end
    self:tick(1000)
    if self.stopped then
      return
    end
  end
  self:tick(SETTLE_MS)
end

function Run:checkNotifications()
  for _, proxy in ipairs(self.proxyList) do
    for _, entry in ipairs(self.harness:Proxy(proxy.id, self.driver.id):Received()) do
      if proxy.rules and entry.message ~= "COMMAND" then
        -- Only what the guide makes mandatory: a notification it doesn't
        -- document may be the driver's own.
        local documented = findNotification(proxy.rules, entry.command)
        if documented then
          local sent = {}
          for key in pairs(type(entry.params) == "table" and entry.params or {}) do
            sent[normalize(key)] = true
          end
          for _, param in ipairs(documented.params or {}) do
            if param.required and not sent[normalize(param.name)] then
              -- A warning, like the static proxy findings: the proxy
              -- contract is implemented a piece at a time.
              self:warn("fuzz_notification_param_missing",
                string.format("%s was sent without its required parameter %s", entry.command, param.name),
                { proxy = proxy.name, name = entry.command, url = documented.url })
            end
          end
        end
      end
    end
  end
end

local function failureLog(entry)
  local level, message = tostring(entry.level or ""), tostring(entry.message or ""):lower()
  return level == "error" or level == "warning" or message:find("error", 1, true) or message:find("fail", 1, true)
end

function Run:checkCommands()
  -- Commands that need the far end are answered after it replies, often
  -- after further commands. A command counts as answered by any notification
  -- or logged failure after it, so only a driver that goes quiet is reported.
  local logs = self.driver:Logs()
  local final = self:notificationCount()
  local lastFailureLog = 0
  for i, entry in ipairs(logs) do
    if failureLog(entry) then
      lastFailureLog = i
    end
  end
  for _, command in ipairs(self.commands) do
    if final == command.sentAt and lastFailureLog <= command.logsAt then
      self:warn("fuzz_command_unanswered",
        string.format("%s %s got no notification or logged failure by the end of the run", command.proxy, command.name),
        { proxy = command.proxy, name = command.name })
    end
  end
end

-- Every real project has the Digital Media driver, the Recently Played agent
-- and at least one room, and Snap One's own media frameworks look them up and
-- watch Digital Media's variables at start-up. Its variable IDs
-- are the ones those frameworks name.

local function variables(names, value)
  local list = {}
  for id, name in pairs(names) do
    list[id] = { id = id, name = name, value = value, type = "STRING" }
  end
  return list
end

local function digitalMedia()
  return { name = "Digital Media", fileName = "control4_digitalaudio.c4i", variables = variables({
    [1002] = "ROOM_HISTORY", [1003] = "ROOM_QUEUE_SETTINGS", [1004] = "QUEUE_STATUS",
    [1005] = "QUEUE_INFO", [1006] = "QUEUE_STATUS_V2", [1007] = "QUEUE_INFO_V2",
    [1008] = "PLAY_PREFERENCE", [1009] = "ROOM_MAP_INFO", [1010] = "AUDIO LATENCY PROFILE",
    [1011] = "MAX_AUDIO_QUALITY", [1012] = "AUDIO_MODE_VER", [2000] = "AUDIO_FORCED_ADV",
  }, "") }
end

-- room is a room as Director has it: a roomdevice.c4i device with the room
-- variables 1000 to 1037, nothing selected and the volume at zero.
local function room()
  local names = {
    "CURRENT_SELECTED_DEVICE", "CURRENT_AUDIO_DEVICE", "CURRENT_VIDEO_DEVICE", "AUDIO_VOLUME_DEVICE",
    "VIDEO_VOLUME_DEVICE", "CURRENT_MEDIA", "", "CURRENT_AUDIO_PATH", "CURRENT_VIDEO_PATH",
    "CURRENT_VIDEO_AUDIO_PATH", "POWER_STATE", "CURRENT_VOLUME", "TEMPERATURE_ID", "TEMPERATURE_CONTROL_ID",
    "SECURITY_SYSTEM_ID", "CURRENT_VOLUME_DEVICE_ID", "HAS_DISCRETE_VOLUME", "HAS_DISCRETE_MUTE", "IS_MUTED",
    "IN_NAVIGATION", "USE_DEFAULT_VOLUMES", "DEFAULT_AUDIO_VOLUME", "DEFAULT_VIDEO_VOLUME", "VOLUME_IS_LINKED",
    "LINKED_ROOM_LIST", "MUTE_IS_LINKED", "ROOMOFF_IS_LINKED", "SELECTIONS_LINKED", "CURRENT_LINKED_MEDIA_SCENE",
    "ROOM_HIDDEN", "MEDIA_SCENE_ACTIVE", "CURRENT MEDIA INFO", "LAST_DEVICE_GROUP", "AVAILABLE_CAMERAS", "POOLS",
    "SCENE_IS_DISCRETE_VOLUME", "PLAYING_AUDIO_DEVICE", "ANNOUNCEMENT_DISABLED",
  }
  local byID = {}
  for i, name in ipairs(names) do
    if name ~= "" then
      byID[999 + i] = name
    end
  end
  return { name = "Room", fileName = "roomdevice.c4i", variables = variables(byID, "0") }
end

local function runOne(seed)
  local run = Run.new(seed)
  local project = { devices = {
    [DIGITAL_MEDIA] = digitalMedia(),
    [100003] = { name = "Recently Played", fileName = "recentlyplayed-agent.c4z" },
    [10] = room(),
  } }
  local okNew, harness = pcall(Harness.new, {
    seed = seed, osVersion = input.osVersion, extension = input.extension, project = project,
  })
  if not okNew then
    run:fail("fuzz_driver_error", "Harness couldn't start: " .. tostring(harness))
    return run
  end
  run.harness = harness
  local okLoad, driver = pcall(harness.Load, harness, {
    driver = input.driver, xml = input.xml, moduleRoot = input.moduleRoot, properties = input.properties,
    fileName = input.fileName,
  })
  if not okLoad then
    local message = tostring(driver)
    if message:find("driverforge/harness", 1, true) then
      -- Harness refused something the driver asked for: a device, variable or
      -- call it has no built-in mock for. That's a gap in the test setup, not a bug in
      -- the driver.
      run:fail("fuzz_setup_incomplete",
        "the driver couldn't start under Harness, which doesn't provide something it needs: " .. message,
        { during = "OnDriverInit" })
    else
      run:fail("fuzz_driver_error", "the driver failed to load: " .. message, { during = "OnDriverInit" })
    end
    return run
  end
  run.driver = driver
  run.stats.started = true
  run.byProxy = rulesByProxy()
  run.proxyList = run:proxies()
  run.commands = {}
  run.surface = driverSurface(input.xml)
  run:settle()
  if run.stopped then
    return run
  end
  local baseline = #harness:Timers()
  run.baseline = baseline
  local actions = {
    { weight = 4, run = run.sendCommand },
    { weight = 3, run = run.programming },
    { weight = 2, run = run.advance },
    { weight = 2, run = run.answerHTTP },
    { weight = 1, run = run.network },
    { weight = 1, run = run.tcp },
  }
  local total = 0
  for _, action in ipairs(actions) do
    total = total + action.weight
  end
  for step = 1, input.steps or 50 do
    if run.stopped then
      return run
    end
    run.step = step
    local roll = run:random(total)
    for _, action in ipairs(actions) do
      roll = roll - action.weight
      if roll <= 0 then
        if not action.run(run) then
          run:advance()
        end
        break
      end
    end
  end
  if run.stopped then
    return run
  end
  run.step = (input.steps or 50) + 1
  run:settle()
  if run.stopped then
    return run
  end
  local timers = #harness:Timers()
  if timers > baseline + TIMER_SLACK then
    run:fail("fuzz_timers_piling",
      string.format("%d timers are pending after the run settles, against %d after startup", timers, baseline),
      { timers = timers, baseline = baseline })
  end
  run:checkNotifications()
  run:checkCommands()
  return run
end

local results = {}
for _, seed in ipairs(input.seeds) do
  local run = runOne(seed)
  results[#results + 1] = {
    seed = seed, failures = run.failures, warnings = run.warnings, stats = run.stats,
    trace = input.trace and run.trace or nil,
  }
end
io.write(json.encode({ runs = results }), "\n")
