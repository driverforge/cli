package proxyrules

import (
	"slices"
	"testing"
)

func lockRules() Rules {
	return Rules{
		Proxy: "lock", Title: "Lock",
		Commands: []Message{
			{Name: "LOCK", URL: "https://docs.example/#lock"},
			{Name: "UNLOCK"},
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
	// Only what the guide makes mandatory: no command is required without a
	// capability, and JAMMED and COLOUR may be the driver's own.
	want := []string{
		CodeParamMissing + ":LOCK_STAUS_CHANGED",
	}
	if got := codes(findings); !slices.Equal(got, want) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	if findings[0].URL != "https://docs.example/#status" || findings[0].Line != 4 {
		t.Errorf("location = %+v", findings[0])
	}
	if c := coverage[0]; c.Commands != 3 || c.Handled != 1 || !slices.Equal(c.Unhandled, []string{"UNLOCK", "SET_VOLUME"}) {
		t.Errorf("coverage = %+v", c)
	}
}

func fanRules() Rules {
	reverse := []CapabilityLink{{Capability: "can_reverse", Kind: "gate", Evidence: "only valid if the can_reverse capability is set to true"}}
	return Rules{
		Proxy: "fan", Title: "Fan",
		Commands: []Message{
			{Name: "ON"},
			{Name: "SET_DIRECTION", URL: "https://docs.example/#set_direction", Capabilities: reverse},
			{Name: "TOGGLE_DIRECTION", Capabilities: reverse},
			{Name: "SET_PRESET", Capabilities: []CapabilityLink{
				{Capability: "can_set_preset", Kind: "gate"}, {Capability: "preset_speed", Kind: "values"},
			}},
		},
	}
}

func TestCheckRequiresWhatADeclaredCapabilityExpects(t *testing.T) {
	driver := Driver{
		Handles: func(name string) bool { return name == "TOGGLE_DIRECTION" },
		Capabilities: map[string]Capability{
			"can_reverse":    {Value: "True", File: "src/driver.xml", Line: 12},
			"can_set_preset": {Value: "false"},
			"preset_speed":   {Value: "3", File: "src/driver.xml", Line: 14},
		},
	}
	findings, _ := Check([]Rules{fanRules()}, driver)
	want := []string{CodeCommandUnhandled + ":SET_DIRECTION", CodeCommandUnhandled + ":SET_PRESET"}
	if got := codes(findings); !slices.Equal(got, want) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	direction := findings[0]
	if direction.File != "src/driver.xml" || direction.Line != 12 || direction.URL != "https://docs.example/#set_direction" {
		t.Errorf("location = %+v", direction)
	}
	if want := "driver.xml sets can_reverse, so the fan proxy sends SET_DIRECTION, which no Lua handles in ReceivedFromProxy"; direction.Message != want {
		t.Errorf("message = %q, want %q", direction.Message, want)
	}
	// can_set_preset is false, but preset_speed still expects SET_PRESET.
	if findings[1].Line != 14 {
		t.Errorf("SET_PRESET reported at %+v", findings[1])
	}
}

func TestCheckIgnoresCapabilitiesSetToNothing(t *testing.T) {
	for _, value := range []string{"", "false", "FALSE", "0", "no"} {
		driver := Driver{
			Handles:      func(string) bool { return false },
			Capabilities: map[string]Capability{"can_reverse": {Value: value}},
		}
		if findings, _ := Check([]Rules{fanRules()}, driver); len(findings) != 0 {
			t.Errorf("can_reverse %q: findings = %v", value, codes(findings))
		}
	}
}

func TestCapabilityWithChildrenIsSet(t *testing.T) {
	if !(Capability{Children: 2}).Set() {
		t.Error("a capability with child elements should count as set")
	}
}

func TestReachableDropsWhatCapabilitiesRuleOut(t *testing.T) {
	rules := Reachable([]Rules{fanRules()}, map[string]Capability{"preset_speed": {Value: "3"}})
	var names []string
	for _, command := range rules[0].Commands {
		names = append(names, command.Name)
	}
	if want := []string{"ON", "SET_PRESET"}; !slices.Equal(names, want) {
		t.Errorf("commands = %v, want %v", names, want)
	}
	if len(fanRules().Commands) != 4 {
		t.Error("Reachable changed its input")
	}
}
