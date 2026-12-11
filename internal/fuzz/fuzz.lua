-- Seeded fault-injection sessions for a Control4 driver under Harness.
--
-- Usage: lua fuzz.lua <input.json>
-- The input names the driver, its driver.xml, the seeds to run, the steps per
-- session and the proxy rules (format 1). One JSON document goes to stdout.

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

local Session = {}
Session.__index = Session

function Session.new(seed)
  return setmetatable({ seed = seed, failures = {}, warnings = {}, step = 0, trace = {} }, Session)
end

function Session:random(n)
  -- 1..n from Harness's seeded generator, so a seed replays exactly.
  return 1 + math.floor(self.harness:random() * n)
end

function Session:pick(list)
  if #list == 0 then
    return nil
  end
  return list[self:random(#list)]
end

function Session:fail(code, message, extra)
  local finding = { code = code, message = message, step = self.step }
  for k, v in pairs(extra or {}) do
    finding[k] = v
  end
  self.failures[#self.failures + 1] = finding
end

function Session:warn(code, message, extra)
  local finding = { code = code, message = message, step = self.step }
  for k, v in pairs(extra or {}) do
    finding[k] = v
  end
  self.warnings[#self.warnings + 1] = finding
end

function Session:note(text)
  self.trace[#self.trace + 1] = string.format("%d: %s", self.step, text)
end

-- run calls fn, recording an error that escapes the driver.
function Session:run(what, fn)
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

local function garbage(session)
  local shapes = {
    function() return "" end,
    function() return '{"' end,
    function() return "<?xml version=\"1.0\"?><" end,
    function() return "null" end,
    function()
      local bytes = {}
      for i = 1, session:random(64) do
        bytes[i] = string.char(session:random(256) - 1)
      end
      return table.concat(bytes)
    end,
  }
  return session:pick(shapes)()
end

local function paramValue(session, param)
  local kind = (param.type or ""):upper()
  if kind == "INT" or kind == "INTEGER" or kind == "NUMBER" or kind == "FLOAT" then
    return tostring(session:pick({ 0, 1, 50, 99, 100, -1, 65535 }))
  elseif kind == "BOOL" or kind == "BOOLEAN" then
    return session:pick({ "True", "False", "true", "false" })
  end
  return session:pick({ "", "0", "1", "ON", "OFF", "test", garbage(session) })
end

function Session:proxies()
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

function Session:sendCommand()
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
  self:note("command " .. choice.proxy.name .. " " .. choice.command.name)
  self.commands[#self.commands + 1] = {
    name = choice.command.name, proxy = choice.proxy.name, step = self.step,
    sentAt = self:notificationCount(), logsAt = #self.driver:Logs(),
  }
  self:run("ReceivedFromProxy " .. choice.command.name, function()
    self.harness:Proxy(choice.proxy.id, self.driver.id):Send(choice.command.name, params)
  end)
  return true
end

function Session:notificationCount()
  local count = 0
  for _, proxy in ipairs(self.proxyList) do
    count = count + #self.harness:Proxy(proxy.id, self.driver.id):Received()
  end
  return count
end

function Session:advance()
  local ms = self:pick({ 0, 100, 1000, 5000, 30000, 120000 })
  self:note("advance " .. ms .. "ms")
  self:run("timers", function() self.harness:AdvanceClock(ms) end)
end

local HTTP_FAULTS = { "drop", "fail", "garble", "error", "delay", "empty" }

function Session:answerHTTP()
  local http = self.harness:Http()
  local pending = http:pending()
  local request = self:pick(pending)
  if not request then
    return false
  end
  local ticket = request.ticket
  local match = function(meta) return meta.ticket == ticket end
  local fault = self:pick(HTTP_FAULTS)
  self:note("http " .. fault .. " " .. tostring(request.method) .. " " .. tostring(request.url))
  self:run("HTTP " .. fault, function()
    if fault == "fail" then
      http:Fail(match, { message = "connection reset" })
    elseif fault == "garble" then
      http:Respond(match, { code = 200, body = garbage(self) })
    elseif fault == "error" then
      http:Respond(match, { code = self:pick({ 400, 401, 404, 500, 503 }), body = garbage(self) })
    elseif fault == "delay" then
      http:Respond(match, { code = 200, body = garbage(self), delay = self:pick({ 1000, 10000, 60000 }) })
    elseif fault == "empty" then
      http:Respond(match, { code = 204, body = "" })
    end
  end)
  return true
end

-- Network endpoints the driver asked for, through Harness's internal table:
-- there is no public list of them.
function Session:endpoints()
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

function Session:network()
  local endpoint = self:pick(self:endpoints())
  if not endpoint then
    return false
  end
  local action = self:pick({ "connect", "disconnect", "garble" })
  self:note("network " .. action .. " " .. endpoint.binding .. ":" .. endpoint.port)
  self:run("network " .. action, function()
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

function Session:tcp()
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
  self:note("tcp " .. action .. " " .. tostring(entry.host) .. ":" .. tostring(entry.port))
  self:run("tcp " .. action, function()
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

-- settle fails every outstanding request and lets the timers run, so the
-- driver reaches the state it rests in after the faults stop.
function Session:settle()
  local http = self.harness:Http()
  for _ = 1, 20 do
    local pending = http:pending()
    if #pending == 0 then
      break
    end
    for _, request in ipairs(pending) do
      local ticket = request.ticket
      self:run("HTTP fail", function()
        http:Fail(function(meta) return meta.ticket == ticket end, { message = "connection reset" })
      end)
    end
    self:run("timers", function() self.harness:AdvanceClock(1000) end)
  end
  for _ = 1, 10 do
    self:run("timers", function() self.harness:AdvanceClock(SETTLE_MS / 10) end)
  end
end

function Session:checkNotifications()
  for _, proxy in ipairs(self.proxyList) do
    for _, entry in ipairs(self.harness:Proxy(proxy.id, self.driver.id):Received()) do
      if proxy.rules and entry.message ~= "COMMAND" then
        local documented = findNotification(proxy.rules, entry.command)
        if not documented then
          self:warn("fuzz_notification_undocumented",
            string.format("%s sent %s, which it doesn't document", proxy.name, tostring(entry.command)),
            { proxy = proxy.name, name = entry.command })
        else
          local sent = {}
          for key in pairs(type(entry.params) == "table" and entry.params or {}) do
            sent[normalize(key)] = true
          end
          for _, param in ipairs(documented.params or {}) do
            if param.required and not sent[normalize(param.name)] then
              self:fail("fuzz_notification_param_missing",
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

function Session:checkCommands()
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
        string.format("%s %s got no notification or logged failure by the end of the session", command.proxy, command.name),
        { proxy = command.proxy, name = command.name })
    end
  end
end

local function runSession(seed)
  local session = Session.new(seed)
  local okNew, harness = pcall(Harness.new, { seed = seed, osVersion = input.osVersion, extension = input.extension })
  if not okNew then
    session:fail("fuzz_driver_error", "Harness couldn't start: " .. tostring(harness))
    return session
  end
  session.harness = harness
  local okLoad, driver = pcall(harness.Load, harness, {
    driver = input.driver, xml = input.xml, moduleRoot = input.moduleRoot, properties = input.properties,
  })
  if not okLoad then
    session:fail("fuzz_driver_error", "the driver failed to load: " .. tostring(driver), { during = "OnDriverInit" })
    return session
  end
  session.driver = driver
  session.byProxy = rulesByProxy()
  session.proxyList = session:proxies()
  session.commands = {}
  session:settle()
  local baseline = #harness:Timers()
  local actions = {
    { weight = 4, run = session.sendCommand },
    { weight = 2, run = session.advance },
    { weight = 2, run = session.answerHTTP },
    { weight = 1, run = session.network },
    { weight = 1, run = session.tcp },
  }
  local total = 0
  for _, action in ipairs(actions) do
    total = total + action.weight
  end
  for step = 1, input.steps or 50 do
    session.step = step
    local roll = session:random(total)
    for _, action in ipairs(actions) do
      roll = roll - action.weight
      if roll <= 0 then
        if not action.run(session) then
          session:advance()
        end
        break
      end
    end
  end
  session.step = (input.steps or 50) + 1
  session:settle()
  local timers = #harness:Timers()
  if timers > baseline + TIMER_SLACK then
    session:fail("fuzz_timers_piling",
      string.format("%d timers are pending after the session settles, against %d after startup", timers, baseline),
      { timers = timers, baseline = baseline })
  end
  session:checkNotifications()
  session:checkCommands()
  return session
end

local results = {}
for _, seed in ipairs(input.seeds) do
  local session = runSession(seed)
  results[#results + 1] = {
    seed = seed, failures = session.failures, warnings = session.warnings,
    trace = #session.failures > 0 and session.trace or nil,
  }
end
io.write(json.encode({ sessions = results }), "\n")
