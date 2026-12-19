-- A driver with a bug for each kind of input fuzzing sends.
local LIGHT = 5001
local SPEEDS = { Fast = 1, Slow = 2 }
local speed = 1

function poll()
  C4:urlGet("https://api.example.com/state", {}, false, function(ticket, data, code)
    if code ~= 200 then
      C4:SetTimer(5000, function() poll() end)
      return
    end
    -- Trusts the body: garbage makes level nil.
    local level = tonumber(data:match('"level":(%d+)'))
    C4:SendToProxy(LIGHT, "LIGHT_LEVEL_CHANGED", { LEVEL = level + 0 })
  end)
end

function OnDriverLateInit()
  poll()
end

function ReceivedFromProxy(idBinding, strCommand, tParams)
  if strCommand == "ON" then
    C4:SendToProxy(LIGHT, "LIGHT_LEVEL_CHANGED", { LEVEL = 100 })
  elseif strCommand == "OFF" then
    C4:SendToProxy(LIGHT, "LIGHT_LEVEL_CHANGED", { LEVEL = 0 })
  end
end

function OnPropertyChanged(name)
  if name == "Mode" then
    -- Assumes the value is one the list offers.
    speed = SPEEDS[Properties["Mode"]] * 2
  end
end

function ExecuteCommand(command, params)
  if command == "Set Fade" then
    -- Assumes the parameter is always sent.
    speed = tonumber(params.Seconds) + 1
  end
end

function TestCondition(name, params)
  if name == "IS_FAST" then
    return speed == 1 and "yes" or "no"
  end
end
