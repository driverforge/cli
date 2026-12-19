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
