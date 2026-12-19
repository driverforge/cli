package proxyrules

import (
	"slices"
	"testing"
)

func lockRules() Rules {
	return Rules{
		Proxy: "lock", Title: "Lock",
		Commands: []Message{
			{Name: "LOCK", Required: true, URL: "https://docs.example/#lock"},
			{Name: "UNLOCK", Required: true},
			{Name: "SET_VOLUME"},
		},
		Notifications: []Message{
			{Name: "LOCK_STATUS_CHANGED", Aliases: []string{"LOCK_STAUS_CHANGED"}, URL: "https://docs.example/#status", Params: []Param{
				{Name: "LOCK STATUS", Required: true}, {Name: "MANUAL"},
			}},
			{Name: "SETTINGS"},
		},
	}
}

func codes(findings []Finding) []string {
	var got []string
	for _, f := range findings {
		got = append(got, f.Code+":"+f.Name)
	}
	return got
}

func TestCheck(t *testing.T) {
	driver := Driver{
		Handles: func(name string) bool { return name == "LOCK" },
		Sends: []Send{
			{File: "driver.lua", Line: 3, Name: "LOCK_STATUS_CHANGED", Params: []string{"lock_status", "MANUAL"}, ParamsKnown: true},
			{File: "driver.lua", Line: 4, Name: "LOCK_STAUS_CHANGED", Params: []string{"MANUAL", "COLOUR"}, ParamsKnown: true},
			{File: "driver.lua", Line: 5, Name: "LOCK_STATUS_CHANGED", ParamsKnown: false},
			{File: "driver.lua", Line: 6, Name: "SETTINGS", Params: []string{"ANYTHING"}, ParamsKnown: true},
			{File: "driver.lua", Line: 7, Name: "JAMMED", ParamsKnown: true},
		},
	}
	findings, coverage := Check([]Rules{lockRules()}, driver)
	// Only what the guide makes mandatory: JAMMED and COLOUR may be the
	// driver's own.
	want := []string{
		CodeCommandUnhandled + ":UNLOCK",
		CodeParamMissing + ":LOCK_STAUS_CHANGED",
	}
	if got := codes(findings); !slices.Equal(got, want) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	if findings[1].URL != "https://docs.example/#status" || findings[1].Line != 4 {
		t.Errorf("location = %+v", findings[1])
	}
	if c := coverage[0]; c.Commands != 3 || c.Handled != 1 || !slices.Equal(c.Unhandled, []string{"UNLOCK", "SET_VOLUME"}) {
		t.Errorf("coverage = %+v", c)
	}
}
