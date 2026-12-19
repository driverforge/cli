package cli

import (
	"slices"
	"strings"
	"testing"
)

const lintXML = `<devicedata><name>Lint</name><version>000001</version>
  <config><script jit="1" file="driver.lua"/>
    <properties><property><name>Debug Mode</name><type>LIST</type><items><item>On</item></items></property></properties>
    <actions>
      <action><name>Get link</name><command>GET_AUTH_LINK</command></action>
      <action><name>Reset</name><command>RESET_ALL</command></action>
    </actions>
    <conditionals>
      <conditional><id>0</id><name>IS_ON</name><type>SIMPLE</type><description>NAME is on</description><sort_order>1</sort_order></conditional>
      <conditional><id>1</id><name>IS_OFF</name><type>SIMPLE</type><description>NAME is off</description><sort_order>1</sort_order></conditional>
      <conditional><id>2</id><name>LEVEL</name><type>SIMPLE</type><description>NAME level</description><sort_order>x</sort_order></conditional>
    </conditionals>
  </config>
</devicedata>`

const lintLua = `ON_ACTION = {}
function ON_ACTION.GetAuthLink() end
local handled = { IS_ON = true, IS_OFF = true, LEVEL = true }
print(Properties["Debug Mode"], Properties["Host"])
if DEBUGPRINT then helper() end
print(typo) -- driverforge:ignore-names typo
`

type lintIssue struct {
	code string
	line float64
	name string
}

func lintIssues(t *testing.T, report map[string]any) []lintIssue {
	t.Helper()
	var got []lintIssue
	for _, raw := range report["issues"].([]any) {
		issue := raw.(map[string]any)
		line, _ := issue["line"].(float64)
		name, _ := issue["name"].(string)
		got = append(got, lintIssue{issue["code"].(string), line, name})
	}
	return got
}

func TestValidateXMLChecksDeclarationsAgainstLua(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeTemplateFixture(t, dir, "src/driver.xml", lintXML)
	writeTemplateFixture(t, dir, "src/driver.lua", lintLua)

	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	report := failedValidation(t, out, code)
	got := lintIssues(t, report)
	want := []lintIssue{
		{"conditional_sort_order_duplicate", 10, "IS_OFF"},
		{"conditional_sort_order_invalid", 11, "LEVEL"},
		{"name_undefined", 5, "helper"}, // the names check's
	}
	if !slices.Equal(got, want) {
		t.Fatalf("issues = %v, want %v", got, want)
	}
	// What the Lua doesn't handle yet, or uses undeclared, is a warning.
	wantWarnings := []string{"property_undeclared@src/driver.lua:4", "action_unhandled@src/driver.xml:6", "test_condition_missing@src/driver.xml:9", "supported_os_undeclared@:0"}
	slices.Sort(wantWarnings)
	if got := validationCodes(t, report, "warnings"); !slices.Equal(got, wantWarnings) {
		t.Fatalf("warnings = %v, want %v", got, wantWarnings)
	}
}

// structXML breaks one rule of the DriverWorks XML guide per line, or two.
const structXML = `<devicedata><name>S</name><version>1</version><control>lua_gen2</control><driver>DriverWorks</driver>
<proxies><proxy proxybindingid="5001">lock</proxy></proxies>
<connections>
<connection><id>5001</id><type>2</type><classes><class><classname>LOCK</classname></class></classes></connection>
<connection><id>6001</id><type>4</type><facing>9</facing><classes><class><classname>TCP</classname><ports><port><number>70000</number></port></ports></class></classes></connection>
<connection><id>6001</id><type>8</type></connection>
</connections>
<config><script file="driver.lua" encryption="3" jit="1"/>
<properties>
<property><name>Mode</name><type>LIST</type><default>Auto</default><items><item>auto</item></items></property>
<property><name>Level</name><type>RANGED_INTEGER</type><minimum>10</minimum><maximum>1</maximum></property>
<property><name>Volume</name><type>RANGED_INTEGER</type><minimum>0</minimum><maximum>10</maximum><default>11</default></property>
<property><name>Host</name><type>TEXT</type></property>
<property><name>Note</name><type>STRING</type><minimum>0</minimum></property>
</properties>
<actions>
<action><name>Go</name><command>GO</command><params><param><name>Room</name><type>VARIABLE_SELECTOR</type><variabletype>zone</variabletype></param><param><name>Pick</name><type>CUSTOM_SELECT:PickList</type></param></params></action>
<action><name>Go</name><command>GO</command></action>
</actions>
<commands>
<command><name>Ping</name><params><param><name>Count</name><type>NUMBER</type></param></params></command>
<command><name>Ping</name></command>
</commands>
</config>
<events>
<event><id>0</id><name>Opened</name><description>When NAME opens</description></event>
<event><id>0</id><name>Closed</name><description>When it closes</description></event>
<event><id>x</id><name>Jammed</name><description>When NAME jams</description></event>
</events>
<conditionals>
<conditional><id>0</id><name>IS_LOCKED</name><type>BOOL</type><description>NAME is locked</description></conditional>
<conditional><id>1</id><name>BATTERY</name><type>NUMBER</type><description>NAME battery</description><minimum>5</minimum></conditional>
<conditional><id>2</id><name>MODE</name><type>LIST</type><description>NAME mode</description></conditional>
<conditional><id>3</id><name>WHEN</name><type>TIME</type><description>NAME</description></conditional>
</conditionals>
</devicedata>`

const structLua = `function ExecuteCommand(cmd) if cmd == "Ping" then end end
C4:FireEvent("Opened")
C4:FireEvent("Locked")
C4:FireEventByID(9)
C4:SendToProxy(5001, "LOCKED", {})
C4:SendToNetwork(6002, 80, "x")
C4:AddEvent(20, "Added", "added at runtime")
C4:FireEvent("Added")
C4:SendToNetwork(6003, 80, "x") -- driverforge:ignore-xml 6003
function TestCondition() end
local handled = { IS_LOCKED = 1, BATTERY = 1, MODE = 1, WHEN = 1 }
`

func TestValidateXMLChecksTheWholeDriverXML(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeTemplateFixture(t, dir, "src/driver.xml", structXML)
	writeTemplateFixture(t, dir, "src/driver.lua", structLua)

	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	report := failedValidation(t, out, code)
	x, lua := "@src/driver.xml:", "@src/driver.lua:"
	wantIssues := []string{
		"control_invalid" + x + "1",
		"script_encryption_invalid" + x + "8",
		"property_default_not_item" + x + "10",
		"property_range_invalid" + x + "11",
		"property_default_out_of_range" + x + "12",
		"property_type_unknown" + x + "13",
		"param_variable_type_invalid" + x + "17",
		"action_name_duplicate" + x + "18",
		"action_command_duplicate" + x + "18",
		"param_type_unknown" + x + "21",
		"command_name_duplicate" + x + "22",
		"event_id_duplicate" + x + "27",
		"event_id_invalid" + x + "28",
		"conditional_text_missing" + x + "31",
		"conditional_range_invalid" + x + "32",
		"conditional_items_missing" + x + "33",
		"conditional_type_unknown" + x + "34",
		"connection_facing_invalid" + x + "5",
		"port_number_invalid" + x + "5",
		"connection_type_invalid" + x + "6",
	}
	slices.Sort(wantIssues)
	if got := validationCodes(t, report, "issues"); !slices.Equal(got, wantIssues) {
		t.Errorf("issues =\n%v\nwant\n%v", got, wantIssues)
	}
	wantWarnings := []string{
		"property_range_ignored" + x + "14",
		"event_description_name_missing" + x + "27",
		"connection_id_duplicate" + x + "6",
		"action_unhandled" + x + "17",
		"custom_select_undefined" + x + "17",
		"event_unfired" + x + "27",
		"event_unfired" + x + "28",
		"event_undeclared" + lua + "3",
		"event_undeclared" + lua + "4",
		"binding_undeclared" + lua + "6",
		"supported_os_undeclared@:0",
		"proxy_rules_unavailable@:0", // signed out
	}
	slices.Sort(wantWarnings)
	if got := validationCodes(t, report, "warnings"); !slices.Equal(got, wantWarnings) {
		t.Errorf("warnings =\n%v\nwant\n%v", got, wantWarnings)
	}
}

func TestValidateXMLTrustsEventsAndBindingsTheLuaComputes(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeTemplateFixture(t, dir, "src/driver.xml", `<devicedata><name>D</name><version>1</version>
<config><script file="driver.lua"/></config>
<events><event><id>0</id><name>Opened</name><description>When NAME opens</description></event></events>
</devicedata>`)
	// A computed event or binding can be anything, so nothing is reported
	// about events fired or bindings used.
	writeTemplateFixture(t, dir, "src/driver.lua", `local id = 6001
C4:CreateNetworkConnection(id, "host")
C4:SendToNetwork(6002, 80, "x")
local name = "Opened"
C4:FireEvent(name)
C4:FireEvent("Locked")
`)
	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	report := passedValidation(t, out, code)
	if got, want := validationCodes(t, report, "warnings"), []string{"event_undeclared@src/driver.lua:6", "supported_os_undeclared@:0"}; !slices.Equal(got, want) {
		t.Errorf("warnings = %v, want %v", got, want)
	}
}

func TestValidateNamesReportsUndefinedReads(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeTemplateFixture(t, dir, "src/driver.xml", lintXML)
	writeTemplateFixture(t, dir, "src/driver.lua", lintLua)

	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	var got []lintIssue
	for _, issue := range lintIssues(t, failedValidation(t, out, code)) {
		if issue.code == "name_undefined" {
			got = append(got, issue)
		}
	}
	if want := []lintIssue{{"name_undefined", 5, "helper"}}; !slices.Equal(got, want) {
		t.Fatalf("issues = %v, want %v", got, want)
	}

	// A global defined in another file, as one build configuration might, counts.
	writeTemplateFixture(t, dir, "src/config.release.lua", "function helper() end\n")
	out, code = runCompatibilityCommand(t, dir, "build", "--dry-run")
	if code == 0 || strings.Contains(out, `"name_undefined"`) {
		t.Fatalf("defined in another file: exit %d: %s", code, out)
	}
}

func TestValidateReportsParseErrorOnce(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	// supportedOs makes the OS check parse the Lua as well as xml and names.
	writeCompatibilityFixture(t, dir, "3.4.2", nil)
	writeTemplateFixture(t, dir, "src/driver.lua", "function (\n")

	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	var parseErrors int
	for _, issue := range lintIssues(t, failedValidation(t, out, code)) {
		if issue.code == "lua_parse_error" {
			parseErrors++
		}
	}
	if parseErrors != 1 {
		t.Fatalf("parse errors reported %d times: %s", parseErrors, out)
	}
}
