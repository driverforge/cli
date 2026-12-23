package driverxml

import "testing"

func TestParseTreeKeepsLinesAndText(t *testing.T) {
	root, err := ParseTree([]byte(`<devicedata>
  <config>
    <script file="driver.lua" JIT="1"/>
    <actions>
      <action><name>Go &amp; stop</name><command>GO</command></action>
      <action><name>Desc&nbsp;here</name></action>
    </actions>
  </config>
</devicedata>`))
	if err != nil {
		t.Fatal(err)
	}
	actions := root.Path("Config", "actions").All("action")
	if len(actions) != 2 || actions[0].Line != 5 || actions[0].Value("name") != "Go & stop" || actions[0].Value("command") != "GO" {
		t.Fatalf("actions = %+v", actions)
	}
	if actions[1].Has("command") || actions[1].Value("command") != "" {
		t.Errorf("second action = %+v", actions[1])
	}
	if jit, ok := root.Path("config", "script").Attr("jit"); !ok || jit != "1" {
		t.Errorf("jit = %q, %v", jit, ok)
	}
	var missing *Node
	if missing.Child("x") != nil || missing.All("x") != nil || missing.Has("x") {
		t.Error("a missing node has children")
	}
}

func TestParseTreeRejectsBrokenXML(t *testing.T) {
	if _, err := ParseTree([]byte(`<devicedata><a></b></devicedata>`)); err == nil {
		t.Error("parsed mismatched tags")
	}
	if _, err := ParseTree([]byte(``)); err == nil {
		t.Error("parsed an empty document")
	}
}

func TestReadCapabilities(t *testing.T) {
	caps, err := ReadCapabilities([]byte(`<devicedata>
  <capabilities>
    <can_reverse>true</can_reverse>
    <hvac_modes>Off,Heat</hvac_modes>
    <colors><color/></colors>
  </capabilities>
</devicedata>`))
	if err != nil {
		t.Fatal(err)
	}
	want := []Capability{
		{Name: "can_reverse", Value: "true", Line: 3},
		{Name: "hvac_modes", Value: "Off,Heat", Line: 4},
		{Name: "colors", Line: 5, Children: 1},
	}
	if len(caps) != len(want) {
		t.Fatalf("caps = %+v", caps)
	}
	for i := range want {
		if caps[i] != want[i] {
			t.Errorf("caps[%d] = %+v, want %+v", i, caps[i], want[i])
		}
	}
}

func TestReadCapabilitiesWithoutAny(t *testing.T) {
	caps, err := ReadCapabilities([]byte(`<devicedata><name>x</name></devicedata>`))
	if err != nil || len(caps) != 0 {
		t.Errorf("caps = %+v, err = %v", caps, err)
	}
}
