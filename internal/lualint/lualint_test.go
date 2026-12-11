package lualint

import (
	"slices"
	"testing"
)

func TestAnalyzeScopes(t *testing.T) {
	src := `
local helper = require("helper")
function OnDriverInit()
  local n = 1
  for i = 1, n do print(i, undefinedLoop) end
  for k, v in pairs(helper) do print(k, v) end
  repeat local done = true until done
  local function fact(x) if x < 2 then return 1 end return x * fact(x - 1) end
  gCounter = fact(n)
end
function LUA_ACTION.AddRelays(params) return params.ACTION end
function Device:Refresh() return self, missingInMethod end
_G.FromGlobalTable = 1
rawset(_G, "FromRawset", 1)
print(gCounter, typo) -- driverforge:ignore-globals typo
print(other) -- driverforge:ignore-globals typo
`
	file, err := Analyze([]byte(src), "driver.lua")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"OnDriverInit", "gCounter", "FromGlobalTable", "FromRawset"} {
		if !file.GlobalWrites[name] {
			t.Errorf("global write %s missing: %v", name, file.GlobalWrites)
		}
	}
	for _, name := range []string{"helper", "n", "fact", "self", "done", "params", "LUA_ACTION.AddRelays"} {
		if file.GlobalWrites[name] {
			t.Errorf("%s recorded as a global write", name)
		}
	}
	reads := map[string]Ref{}
	for _, ref := range file.GlobalReads {
		reads[ref.Name] = ref
	}
	for _, name := range []string{"helper", "n", "i", "k", "v", "done", "fact", "self", "x", "params"} {
		if _, ok := reads[name]; ok {
			t.Errorf("local %s read as a global", name)
		}
	}
	for name, line := range map[string]int{"undefinedLoop": 5, "LUA_ACTION": 11, "Device": 12, "missingInMethod": 12, "other": 16} {
		if ref, ok := reads[name]; !ok || ref.Line != line || ref.Ignored {
			t.Errorf("read %s = %+v, want line %d not ignored", name, ref, line)
		}
	}
	if !reads["typo"].Ignored {
		t.Errorf("typo should be ignored: %+v", reads["typo"])
	}
	for _, name := range []string{"AddRelays", "Refresh", "ACTION", "helper"} {
		if !file.Mentions[name] {
			t.Errorf("mention %s missing", name)
		}
	}
}

func TestAnalyzePropertyRefs(t *testing.T) {
	src := `
local a = Properties["Debug Mode"]
local b = Properties.Host
C4:UpdateProperty("Status", "ok")
C4:UpdatePropertyList("Zones", "a,b")
C4:SetPropertyAttribs("Secret", 1) -- driverforge:ignore-xml
local name = "dynamic"
local c = Properties[name]
local function shadow(Properties) return Properties["Local"] end
`
	file, err := Analyze([]byte(src), "driver.lua")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ref := range file.PropertyRefs {
		got = append(got, ref.Name)
		if ref.Ignored != (ref.Name == "Secret") {
			t.Errorf("%s ignored = %v", ref.Name, ref.Ignored)
		}
	}
	if want := []string{"Debug Mode", "Host", "Status", "Zones", "Secret"}; !slices.Equal(got, want) {
		t.Errorf("property refs = %v, want %v", got, want)
	}
}

func TestAnalyzeParseError(t *testing.T) {
	if _, err := Analyze([]byte("function ("), "bad.lua"); err == nil {
		t.Fatal("expected a parse error")
	}
}

func TestAnalyzeGuardedReads(t *testing.T) {
	src := `
if DEBUGPRINT then print(1) end
local v = OptionalDefault or 1
if callback ~= nil and type(callback) == "function" then callback() end
while not Ready do end
local x = Plain
`
	file, err := Analyze([]byte(src), "driver.lua")
	if err != nil {
		t.Fatal(err)
	}
	guarded := map[string][]bool{}
	for _, ref := range file.GlobalReads {
		guarded[ref.Name] = append(guarded[ref.Name], ref.Guarded)
	}
	want := map[string][]bool{
		"DEBUGPRINT": {true}, "OptionalDefault": {true}, "Ready": {true}, "Plain": {false},
		// The nil test and type() guard; the call inside the block is a real read.
		"callback": {true, true, false},
	}
	for name, flags := range want {
		if !slices.Equal(guarded[name], flags) {
			t.Errorf("%s guarded = %v, want %v", name, guarded[name], flags)
		}
	}
}

func TestAnalyzeProxySends(t *testing.T) {
	src := `C4:SendToProxy(5001, "LOCK_STATUS_CHANGED", { LOCK_STATUS = "locked", ["MANUAL"] = true })
C4:SendToProxy(5001, "ONLINE_CHANGED", params)
C4:SendToProxy(5001, "OFF")
C4:SendToProxy(5001, name, {})
C4:SendToProxy(5001, "X", { [key] = 1 }) -- driverforge:ignore-proxy
`
	file, err := Analyze([]byte(src), "driver.lua")
	if err != nil {
		t.Fatal(err)
	}
	if len(file.ProxySends) != 4 {
		t.Fatalf("sends = %+v", file.ProxySends)
	}
	first := file.ProxySends[0]
	if first.Name != "LOCK_STATUS_CHANGED" || first.Line != 1 || !first.ParamsKnown || !slices.Equal(first.Params, []string{"LOCK_STATUS", "MANUAL"}) {
		t.Errorf("first = %+v", first)
	}
	if file.ProxySends[1].ParamsKnown || !file.ProxySends[2].ParamsKnown || len(file.ProxySends[2].Params) != 0 {
		t.Errorf("params known = %+v", file.ProxySends[1:3])
	}
	if last := file.ProxySends[3]; !last.Ignored || last.ParamsKnown {
		t.Errorf("last = %+v", last)
	}
}
