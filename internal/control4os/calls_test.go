package control4os

import (
	"reflect"
	"testing"
)

func TestCallsReportsScopesAndInlineIgnores(t *testing.T) {
	source := `-- C4:Comment()
local example = "C4:Fake() -- driverforge:ignore-os"
if C4.Available and type(C4.Other) == "function" then
  C4:Available()
  C4.Other(C4)
else
  C4:Available()
end
local value = C4.New and C4["New"](C4)
if not (nil ~= C4.More) then
  C4:More()
else
  C4:More()
end
C4:Skip() -- driverforge:ignore-os C4:Skip
C4:Keep() -- driverforge:ignore-os C4:Different
C4:Another("-- driverforge:ignore-os")
local function closure()
  return {x = C4:Nested() + 1}
end
for i = C4:Start(), 9 do
  do C4:Loop() end
end
for _, x in C4:Values() do end
repeat C4:Once() until C4:Done()
while C4.LoopCheck do C4:LoopCheck() end
`
	want := []Call{
		{Name: "C4:Available", Line: 4, Guarded: true},
		{Name: "C4:Other", Line: 5, Guarded: true},
		{Name: "C4:Available", Line: 7},
		{Name: "C4:New", Line: 9, Guarded: true},
		{Name: "C4:More", Line: 11},
		{Name: "C4:More", Line: 13, Guarded: true},
		{Name: "C4:Skip", Line: 15, Ignored: true},
		{Name: "C4:Keep", Line: 16},
		{Name: "C4:Another", Line: 17},
		{Name: "C4:Nested", Line: 19},
		{Name: "C4:Start", Line: 21},
		{Name: "C4:Loop", Line: 22},
		{Name: "C4:Values", Line: 24},
		{Name: "C4:Once", Line: 25},
		{Name: "C4:Done", Line: 25},
		{Name: "C4:LoopCheck", Line: 26, Guarded: true},
	}
	got, err := Calls([]byte(source), "driver.lua")
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %#v\nwant = %#v\nerror = %v", got, want, err)
	}
}

func TestCallsRejectsInvalidLua(t *testing.T) {
	if _, err := Calls([]byte("if then"), "bad.lua"); err == nil {
		t.Fatal("accepted invalid Lua")
	}
}
