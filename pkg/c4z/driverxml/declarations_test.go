package driverxml

import "testing"

func TestReadDeclarations(t *testing.T) {
	src := `<devicedata>
  <config>
    <properties>
      <property><name>Debug Mode</name><type>LIST</type></property>
      <property>
        <name>Host</name>
      </property>
    </properties>
    <actions>
      <action>
        <name>Add and Connect Relays</name>
        <command>AddRelays</command>
        <params><param><name>Outlet</name></param></params>
      </action>
    </actions>
    <conditionals>
      <conditional><id>0</id><name>LIGHT_ON</name><sort_order>0</sort_order></conditional>
      <conditional><id>1</id><name>LIGHT_OFF</name></conditional>
    </conditionals>
  </config>
</devicedata>`
	got, err := ReadDeclarations([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Properties) != 2 || got.Properties[0] != (Declared{"Debug Mode", 4}) || got.Properties[1] != (Declared{"Host", 5}) {
		t.Errorf("properties = %+v", got.Properties)
	}
	if want := []Action{{Declared{"Add and Connect Relays", 10}, "AddRelays"}}; len(got.Actions) != 1 || got.Actions[0] != want[0] {
		t.Errorf("actions = %+v", got.Actions)
	}
	if len(got.Conditionals) != 2 {
		t.Fatalf("conditionals = %+v", got.Conditionals)
	}
	want := []Conditional{
		{Declared: Declared{"LIGHT_ON", 17}, ID: "0", SortOrder: "0", HasSort: true},
		{Declared: Declared{"LIGHT_OFF", 18}, ID: "1"},
	}
	for i := range want {
		if got.Conditionals[i] != want[i] {
			t.Errorf("conditional %d = %+v, want %+v", i, got.Conditionals[i], want[i])
		}
	}
}

func TestReadDeclarationsTopLevelConditionals(t *testing.T) {
	got, err := ReadDeclarations([]byte(`<devicedata><conditionals><conditional><name>X</name></conditional></conditionals></devicedata>`))
	if err != nil || len(got.Conditionals) != 1 || got.Conditionals[0].Name != "X" {
		t.Fatalf("got %+v, %v", got, err)
	}
}
