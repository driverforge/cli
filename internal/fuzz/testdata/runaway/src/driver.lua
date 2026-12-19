local POLL_MS = 30000
local RETRY_MS = 5000
local pollTimer

local poll

-- Polls every 30 seconds, or every 5 after a failure. The bug: a failure
-- starts another repeating timer without cancelling the one that fired.
local function startPolling(interval)
  pollTimer = C4:SetTimer(interval, function() poll() end, true)
end

poll = function()
  C4:urlGet("http://pump.local/status", {}, false, function(_, body, code, _, err)
    if err or code ~= 200 then
      startPolling(RETRY_MS)
      return
    end
    local status = C4:JsonDecode(body)
    if type(status) == "table" then
      C4:UpdateProperty("Pump", status.running and "Running" or "Stopped")
    end
  end)
end

function OnDriverLateInit()
  startPolling(POLL_MS)
end
