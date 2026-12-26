-- The Remote4 runtime: the plain Lua process `driverforge run` spawns on
-- the developer's machine. It loads the driver's source, dispatches the
-- callbacks the CLI relays from the controller, and proxies every `C4` call
-- back through the CLI. Protocol: docs/remote4-protocol.md "CLI ↔ runtime".
--
--   lua runtime.lua --src <dir> [--entry driver.lua] [--config <name>] [--config-value <key>=<value>]...
--                   [--mobdebug host:port]
--
-- stdin  : JSON lines from the CLI (callback, c4_response, reload, shutdown)
-- stdout : JSON lines to the CLI; `print` is redirected into a message so the
--          driver's output reaches the terminal without corrupting the stream.
--
-- Runs under Lua 5.1 / LuaJIT, the same dialect as the controller.

local unpack = table.unpack or unpack
local function pack(...) return { n = select('#', ...), ... } end

local PROTOCOL_VERSION = 1

-- Arguments -----------------------------------------------------------------

local opts = { entry = 'driver.lua' }
do
    local args = arg or {}
    local i = 1
    while i <= #args do
        local a = args[i]
        if a == '--src' then opts.src = args[i + 1]; i = i + 2
        elseif a == '--entry' then opts.entry = args[i + 1]; i = i + 2
        elseif a == '--config' then opts.config = args[i + 1]; i = i + 2
        elseif a == '--config-value' then
            local key, value = (args[i + 1] or ''):match('^([^=]+)=(.*)$')
            if key then
                opts.configValues = opts.configValues or {}
                opts.configValues[key] = value
            end
            i = i + 2
        elseif a == '--modules' then opts.modules = args[i + 1]; i = i + 2
        elseif a == '--mobdebug' then opts.mobdebug = args[i + 1] or 'localhost:8172'; i = i + 2
        else i = i + 1 end
    end
end

-- The codec sits beside this file; resolve it relative to the script path so
-- the runtime works from any working directory.
local here = (arg and arg[0] or 'runtime.lua'):match('^(.*)[/\\]') or '.'
package.path = here .. '/?.lua;' .. package.path
local json = require('json')

-- Transport -----------------------------------------------------------------

local stdout, stdin = io.stdout, io.stdin

local function emit(msg)
    msg.v = PROTOCOL_VERSION
    stdout:write(json.encode(msg), '\n')
    stdout:flush()
end

local function readMessage()
    while true do
        local line = stdin:read('*l')
        if line == nil then return nil end
        if line:match('^%s*{') then
            local ok, msg = pcall(json.decode, line)
            if ok and type(msg) == 'table' then return msg end
            emit({ type = 'log', level = 'warn', message = 'runtime: bad message from CLI: ' .. tostring(msg) })
        end
    end
end

local realPrint = print
function print(...)
    local parts = {}
    for i = 1, select('#', ...) do parts[i] = tostring((select(i, ...))) end
    emit({ type = 'print', text = table.concat(parts, '\t') })
end

local function fatal(err)
    emit({ type = 'fatal', error = tostring(err) })
    os.exit(1)
end

if not opts.src then fatal('runtime: --src <dir> is required') end

-- Value encoding ------------------------------------------------------------
-- Mirrors the stub's rules from the laptop side: functions become handles the
-- controller can invoke, proxies become the controller's object references.

local fnHandles = setmetatable({}, { __mode = 'k' }) -- function -> handle
local fnByHandle = {}                                  -- handle -> function
local nextFn = 0
local proxyRef = setmetatable({}, { __mode = 'k' })    -- proxy -> ref id
local proxyById = {}                                   -- ref id -> proxy

local call -- forward declaration

local function newProxy(id, typ)
    local proxy = proxyById[id]
    if proxy then return proxy end
    proxy = setmetatable({}, {
        __index = function(_, method)
            return function(_, ...) return call(id, method, ...) end
        end,
        __tostring = function() return 'remote4 ' .. tostring(typ) .. ' #' .. id end,
    })
    proxyById[id] = proxy
    proxyRef[proxy] = id
    return proxy
end

-- JSON object keys are strings, so a map keyed by anything else — GetDevices'
-- { [deviceid] = {...} } — would arrive keyed by "123" and miss every numeric
-- lookup. Such a table travels as { ["$kv"] = { {k, v}, ... } } instead.
local function hasNonStringKey(v)
    if json.arrayLength(v) then return false end
    for k in pairs(v) do
        if type(k) ~= 'string' then return true end
    end
    return false
end

local encodeValue
encodeValue = function(v, depth)
    local t = type(v)
    if t == 'nil' or t == 'boolean' or t == 'number' or t == 'string' then return v end
    if t == 'function' then
        local handle = fnHandles[v]
        if not handle then
            nextFn = nextFn + 1
            handle = nextFn
            fnHandles[v] = handle
            fnByHandle[handle] = v
        end
        return { ['$fn'] = handle }
    end
    if t == 'table' then
        if proxyRef[v] then return { ['$ref'] = proxyRef[v] } end
        if (depth or 0) > 32 then error('remote4: value nests too deeply to send', 0) end
        if hasNonStringKey(v) then
            local pairsOut = {}
            for k, x in pairs(v) do
                pairsOut[#pairsOut + 1] = { encodeValue(k, (depth or 0) + 1), encodeValue(x, (depth or 0) + 1) }
            end
            return { ['$kv'] = pairsOut }
        end
        local out = {}
        for k, x in pairs(v) do out[k] = encodeValue(x, (depth or 0) + 1) end
        if type(v.n) == 'number' then out.n = v.n end
        return out
    end
    error('remote4: cannot send a ' .. t .. ' to the controller', 0)
end

local function encodeList(list)
    local out = { n = list.n }
    for i = 1, list.n do out[i] = encodeValue(list[i]) end
    return out
end

local decodeValue
decodeValue = function(v)
    if type(v) ~= 'table' then return v end
    if v['$ref'] ~= nil then return newProxy(v['$ref'], v['$type']) end
    if v['$kv'] ~= nil then
        local out = {}
        for _, kv in ipairs(v['$kv']) do
            local k = decodeValue(kv[1])
            if k ~= nil then out[k] = decodeValue(kv[2]) end
        end
        return out
    end
    local out = {}
    for k, x in pairs(v) do
        if k ~= 'n' then out[k] = decodeValue(x) end
    end
    if type(v.n) == 'number' then out.n = v.n end
    return out
end

local function decodeList(list, argc)
    local out = { n = argc or (list and list.n) or 0 }
    for i = 1, out.n do out[i] = decodeValue(list and list[i]) end
    return out
end

-- Calls into the controller ---------------------------------------------------

local pendingCallbacks = {}
local pendingReload = false
local shuttingDown = false
local nextCall = 0

local handleControlMessage -- forward declaration (reload/shutdown)

call = function(ref, method, ...)
    nextCall = nextCall + 1
    local id = nextCall
    local args = pack(...)
    emit({ type = 'c4_call', id = id, ref = ref, method = method, args = encodeList(args), argc = args.n })
    while true do
        local msg = readMessage()
        if msg == nil then os.exit(0) end
        if msg.type == 'c4_response' and msg.id == id then
            if not msg.ok then error(tostring(msg.error), 0) end
            local results = decodeList(msg.results, msg.argc)
            return unpack(results, 1, results.n)
        elseif msg.type == 'callback' then
            pendingCallbacks[#pendingCallbacks + 1] = msg
        else
            handleControlMessage(msg)
        end
    end
end

-- The local C4 ---------------------------------------------------------------

local AGENT_DRIVER_PATTERN = '^anvil%-agent.*%.c4z$'

local function stripN(v)
    if type(v) ~= 'table' then return v end
    local out = {}
    for k, x in pairs(v) do
        if k ~= 'n' then out[k] = stripN(x) end
    end
    return out
end

Properties = Properties or {}
PersistData = PersistData or {}

C4 = setmetatable({
    JsonEncode = function(_, v) return json.encode(v) end,
    JsonDecode = function(_, s)
        local ok, v = pcall(json.decode, s)
        if not ok or v == json.null then return nil end
        return stripN(v)
    end,
    -- The developer's own vendored SDK must find no agent, so it stays inert
    -- and the stub's SDK remains the single instrumentation point.
    GetDevicesByC4iName = function(_, name)
        if type(name) == 'string' and name:match(AGENT_DRIVER_PATTERN) then return {} end
        return call(nil, 'GetDevicesByC4iName', name)
    end,
    UpdateProperty = function(_, name, value, ...)
        Properties[name] = value
        return call(nil, 'UpdateProperty', name, value, ...)
    end,
}, {
    __index = function(_, method)
        return function(_, ...) return call(nil, method, ...) end
    end,
})

-- Loading the driver ---------------------------------------------------------

local function fileExists(path)
    local f = io.open(path, 'r')
    if f then f:close() return true end
    return false
end

local projectModules = {}

-- The squishy's Module declarations: a require resolves to the file the build
-- bundles under that name, which need not sit at the name's dotted path
-- (vendored libraries registered under their upstream names).
local declaredModules = {}
if opts.modules then
    local f = io.open(opts.modules, 'r')
    if f then
        for line in f:lines() do
            local name, path = line:match('^([^\t]+)\t(.+)$')
            if name then declaredModules[name] = path end
        end
        f:close()
    end
end

-- Lua 5.1 names the searcher list package.loaders; 5.2+ package.searchers.
local searchers = package.loaders or package.searchers
table.insert(searchers, 2, function(name)
    local rel = name:gsub('%.', '/')
    local candidates = { opts.src .. '/' .. rel .. '.lua', opts.src .. '/' .. rel .. '/init.lua' }
    if declaredModules[name] then table.insert(candidates, 1, opts.src .. '/' .. declaredModules[name]) end
    for _, candidate in ipairs(candidates) do
        if fileExists(candidate) then
            local chunk, err = loadfile(candidate)
            if not chunk then error(err, 0) end
            projectModules[name] = true
            return chunk
        end
    end
    return nil
end)

-- loadConfig loads a config override with its ${mock.<name>.host}
-- placeholders filled, as `driverforge build` fills them. The chunk keeps the
-- file's name, so errors and breakpoints still point at it.
local function loadConfig(path)
    if not opts.configValues then return loadfile(path) end
    local f, err = io.open(path, 'rb')
    if not f then return nil, err end
    local text = f:read('*a')
    f:close()
    local missing
    text = text:gsub('%${(mock%.[%a_][%w_]*%.host)}', function(name)
        local value = opts.configValues[name]
        if value == nil then missing = missing or name; return nil end
        return value
    end)
    if missing then return nil, path .. ': ${' .. missing .. '} has no value' end
    return (loadstring or load)(text, '@' .. path)
end

-- `driverforge build` swaps config.<configuration>.lua in as config.lua; do
-- the same here so the driver sees the configuration it was asked to debug.
local function installConfigMapping()
    package.loaded['config'] = nil
    package.preload['config'] = nil
    if not opts.config then return end
    local candidate = opts.src .. '/config.' .. opts.config .. '.lua'
    if fileExists(candidate) then
        package.preload['config'] = function(...)
            local chunk, err = loadConfig(candidate)
            if not chunk then error(err, 0) end
            projectModules['config'] = true
            return chunk(...)
        end
    end
end

local function functionGlobals()
    local names = {}
    for k, v in pairs(_G) do
        if type(k) == 'string' and type(v) == 'function' then names[k] = true end
    end
    return names
end

local baseline = functionGlobals()
baseline.print = true

local function handlerNames()
    local names = {}
    for k in pairs(functionGlobals()) do
        if not baseline[k] then names[#names + 1] = k end
    end
    table.sort(names)
    return names
end

-- The driver's own SDK runs here without an agent (it could not pass the
-- agent's verification from this side), so its logger would forward nothing.
-- Stand in for the SDK's one public entry point instead: Driverforge:Init
-- wraps the driver's logger exactly as the SDK would, and each line travels to
-- the stub, whose verified SDK sends it to Anvil. The SDK defines
-- `Driverforge = Driverforge or {...}`, so this stand-in survives its load.
local LOG_LEVELS = { 'fatal', 'error', 'warn', 'info', 'debug', 'trace' }

-- The trace ID of the call running now, if the stub's SDK records it: its
-- log lines carry it, so the SDK keeps them under its event.
local currentTraceId

local function wrapLogger(logger, logMap)
    if type(logger) ~= 'table' or logger._remote4Wrapped then return end
    for _, level in ipairs(LOG_LEVELS) do
        local name = logMap and logMap[level]
        if not name then
            for _, variant in ipairs({ level, level:sub(1, 1):upper() .. level:sub(2), level:upper() }) do
                if type(logger[variant]) == 'function' then name = variant break end
            end
        end
        local original = name and logger[name]
        if type(original) == 'function' then
            local levelName = level:upper()
            logger[name] = function(self, ...)
                -- Colon (`Log:Info(x)`) and dot (`Log.Info(x)`) call styles.
                local args = self == logger and pack(...) or pack(self, ...)
                local ok, encoded = pcall(encodeList, args)
                if ok then
                    emit({ type = 'forward_log', level = levelName, args = encoded, argc = args.n,
                        traceId = currentTraceId })
                end
                return original(self, ...)
            end
        end
    end
    logger._remote4Wrapped = true
end

local function installSDKStandIn()
    Driverforge = {
        Init = function(_, _, opts)
            if type(opts) == 'table' then wrapLogger(opts.logger, opts.logMap) end
        end,
    }
end

-- Errors take the same route as logs: to the stub, whose SDK sends them to
-- Anvil. Each carries the SDK's own structured trace, captured here while the
-- failing frames are live, using the SDK's diagnostics module (bundled in the
-- driver's SDK) so the trace has exactly the shape Anvil expects.
local firstExceptionTrace -- the deepest capture made during the current call

local function diagnostics()
    local d = package.loaded['diagnostics']
    if type(d) == 'table' and type(d.capture) == 'function' then return d end
end

-- Before late init the SDK catches a handler's error, captures its trace and
-- rethrows; by the time the error reaches the runtime the original frames are
-- gone. Remember the first exception trace captured during a call — the
-- innermost one, at the original throw site — so the runtime reports that.
local function watchDiagnostics()
    local d = diagnostics()
    if not d or d._remote4Watched then return end
    local capture = d.capture
    d.capture = function(options)
        local trace = capture(options)
        if type(options) == 'table' and options.captureKind == 'exception' and firstExceptionTrace == nil then
            firstExceptionTrace = trace
        end
        return trace
    end
    d._remote4Watched = true
end

local function captureTrace(kind, boundary)
    local d = diagnostics()
    if not d then return nil end
    local ok, trace = pcall(d.capture, { captureKind = kind, boundary = boundary })
    if ok and type(trace) == 'table' then return trace end
end

local function forwardError(message, trace, eventName)
    emit({ type = 'forward_error', error = tostring(message), name = eventName, trace = trace })
end

-- run calls fn under xpcall. Returns xpcall's results (the error value is
-- the traceback) and, when it failed, { message, trace }: the error as raised
-- and its structured trace.
local function run(fn, ...)
    local args = pack(...)
    local caught
    local function onError(err)
        caught = { message = err, trace = firstExceptionTrace or captureTrace('exception', onError) }
        if type(err) ~= 'string' then return err end
        return debug.traceback(err, 2)
    end
    firstExceptionTrace = nil
    watchDiagnostics()
    local results = pack(xpcall(function() return fn(unpack(args, 1, args.n)) end, onError))
    firstExceptionTrace = nil
    return results, caught
end

-- protect is run, forwarding any error with its trace.
local function protect(eventName, fn, ...)
    local results, caught = run(fn, ...)
    if not results[1] and caught then forwardError(caught.message, caught.trace, eventName) end
    return results
end

-- A driver's own Anvil:CaptureError calls reach the same place. The SDK's
-- version runs too, untouched; here it has no agent and sends nothing.
local function wrapCaptureError()
    if type(Anvil) ~= 'table' or type(Anvil.CaptureError) ~= 'function' or Anvil._remote4Wrapped then return end
    local original = Anvil.CaptureError
    local function relay(self, message, stacktrace, context)
        local trace = type(stacktrace) == 'table' and stacktrace or captureTrace('callsite', relay)
        forwardError(message, trace, type(context) == 'table' and context.eventName or nil)
        return original(self, message, stacktrace, context)
    end
    Anvil.CaptureError = relay
    Anvil._remote4Wrapped = true
end

local function loadDriver()
    installSDKStandIn()
    installConfigMapping()
    for name in pairs(projectModules) do package.loaded[name] = nil end
    projectModules = {}
    local path = opts.src .. '/' .. opts.entry
    local chunk, err = loadfile(path)
    if not chunk then return false, err end
    local results = protect(nil, chunk)
    if not results[1] then return false, results[2] end
    wrapCaptureError()
    return true
end

if opts.mobdebug then
    local host, port = opts.mobdebug:match('^([^:]*):?(%d*)$')
    local ok, mobdebug = pcall(require, 'mobdebug')
    if ok then
        mobdebug.start(host ~= '' and host or nil, tonumber(port))
    else
        emit({ type = 'log', level = 'warn', message = 'mobdebug not installed (luarocks install mobdebug); continuing without a debugger' })
    end
end

-- Compile only, for now. Drivers routinely call C4 at file scope
-- (C4:GetDriverFileName() in a logger, say), and those calls can only be
-- answered once the stub is live on the controller — so the entry file is
-- checked for syntax here and run when the CLI sends `load`. A syntax error
-- still stops the session before the controller is touched.
do
    local path = opts.src .. '/' .. opts.entry
    local chunk, err = loadfile(path)
    if not chunk then fatal(err) end
    emit({ type = 'compiled', entry = opts.entry })
end

local loaded = false

-- Dispatch -------------------------------------------------------------------

-- The controller's constant globals, captured by the stub, installed where
-- the local interpreter has nothing of that name.
local function installEnvironment(ctx)
    if type(ctx) ~= 'table' or type(ctx.env) ~= 'table' then return end
    for name, v in pairs(stripN(ctx.env)) do
        if _G[name] == nil then _G[name] = v end
    end
end

local function installContext(ctx)
    if type(ctx) ~= 'table' then return end
    if type(ctx.properties) == 'table' then Properties = stripN(decodeValue(ctx.properties)) end
    if type(ctx.persist) == 'table' then PersistData = stripN(decodeValue(ctx.persist)) end
end

-- The parameter names of the function a call ran, as the SDK reads them on
-- the controller, so its event names its arguments the same way. A callback
-- global here is the driver's own SDK's wrapper, which takes `...`; the SDK
-- keeps the driver's handler in EventHandlers, and the names are read off that.
local function parameterNames(fn, name)
    local client = package.loaded['client']
    local own = type(client) == 'table' and type(client.EventHandlers) == 'table' and client.EventHandlers[name]
    if type(own) == 'function' then fn = own end
    local names = {}
    for i = 1, 64 do
        local ok, name = pcall(debug.getlocal, fn, i)
        if not ok or type(name) ~= 'string' or name:sub(1, 1) == '(' then break end
        names[i] = name
    end
    if #names > 0 then return { n = #names, unpack(names) } end
end

-- A callback the stub forwarded. One with a traceId (an invocation such as
-- driverforge call, or a callback when the stub has its SDK) is recorded by
-- the stub's SDK from the answer, so its error comes back in the answer, with
-- its trace, instead of being reported separately.
local function dispatch(msg)
    installContext(msg.ctx)
    local fn
    if msg.name == '__fn' then
        fn = fnByHandle[msg.fn]
    else
        fn = rawget(_G, msg.name)
    end
    local function respond(fields)
        fields.type, fields.id, fields.name, fields.traceId = 'callback_response', msg.id, msg.name, msg.traceId
        if msg.traceId and fields.handled ~= false then fields.paramNames = parameterNames(fn, msg.name) end
        emit(fields)
    end
    if type(fn) ~= 'function' then
        respond({ ok = true, handled = false })
        return
    end
    local args = decodeList(msg.args, msg.argc)
    wrapCaptureError()
    local results, caught
    if msg.traceId then
        currentTraceId = msg.traceId
        results, caught = run(fn, unpack(args, 1, args.n))
        currentTraceId = nil
    else
        results = protect(msg.name ~= '__fn' and msg.name or nil, fn, unpack(args, 1, args.n))
    end
    if not results[1] then
        if msg.traceId and caught then
            respond({ ok = false, error = tostring(caught.message), trace = caught.trace })
        else
            respond({ ok = false, error = tostring(results[2]) })
        end
        return
    end
    local out = pack(unpack(results, 2, results.n))
    local okEncode, encoded = pcall(encodeList, out)
    if not okEncode then
        respond({ ok = true, handled = true, argc = 0 })
        return
    end
    respond({ ok = true, handled = true, results = encoded, argc = out.n })
end

local function reload()
    pendingReload = false
    local ok, err = loadDriver()
    if ok then
        local handlers = handlerNames()
        emit({ type = 'reloaded', ok = true, handlers = { n = #handlers, unpack(handlers) } })
    else
        emit({ type = 'reloaded', ok = false, error = tostring(err) })
    end
end

local pendingLoad = false

local function load()
    pendingLoad = false
    local ok, err = loadDriver()
    if not ok then fatal(err) end
    loaded = true
    local handlers = handlerNames()
    emit({ type = 'ready', entry = opts.entry, handlers = { n = #handlers, unpack(handlers) } })
end

handleControlMessage = function(msg)
    if msg.type == 'load' then
        installEnvironment(msg.ctx)
        pendingLoad = true
    elseif msg.type == 'reload' then
        pendingReload = loaded
    elseif msg.type == 'shutdown' then
        shuttingDown = true
    end
end

while not shuttingDown do
    if pendingLoad then
        load()
    elseif pendingReload then
        reload()
    elseif loaded and #pendingCallbacks > 0 then
        dispatch(table.remove(pendingCallbacks, 1))
    else
        local msg = readMessage()
        if msg == nil then break end
        if msg.type == 'callback' then
            pendingCallbacks[#pendingCallbacks + 1] = msg
        else
            handleControlMessage(msg)
        end
    end
end

os.exit(0)
