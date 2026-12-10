package cli

import (
	"slices"
	"testing"
)

const lintXML = `<devicedata><name>Lint</name><version>000001</version>
  <config><script jit="1" file="driver.lua"/>
    <properties><property><name>Debug Mode</name><type>LIST</type></property></properties>
    <actions>
      <action><name>Get link</name><command>GET_AUTH_LINK</command></action>
      <action><name>Reset</name><command>RESET_ALL</command></action>
    </actions>
    <conditionals>
      <conditional><id>0</id><name>IS_ON</name><sort_order>1</sort_order></conditional>
      <conditional><id>1</id><name>IS_OFF</name><sort_order>1</sort_order></conditional>
      <conditional><id>2</id><name>LEVEL</name><sort_order>x</sort_order></conditional>
    </conditionals>
  </config>
</devicedata>`

const lintLua = `ON_ACTION = {}
function ON_ACTION.GetAuthLink() end
local handled = { IS_ON = true, IS_OFF = true, LEVEL = true }
print(Properties["Debug Mode"], Properties["Host"])
if DEBUGPRINT then helper() end
print(typo) -- driverforge:ignore-globals typo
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

	out, code := runCompatibilityCommand(t, dir, "validate", "xml")
	got := lintIssues(t, failedValidation(t, out, code))
	want := []lintIssue{
		{"conditional_sort_order_duplicate", 10, "IS_OFF"},
		{"conditional_sort_order_invalid", 11, "LEVEL"},
		{"property_undeclared", 4, "Host"},
		{"action_unhandled", 6, "RESET_ALL"},
		{"test_condition_missing", 9, ""},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("issues = %v, want %v", got, want)
	}
}

func TestValidateGlobalsReportsUndefinedReads(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeTemplateFixture(t, dir, "src/driver.xml", lintXML)
	writeTemplateFixture(t, dir, "src/driver.lua", lintLua)

	out, code := runCompatibilityCommand(t, dir, "validate", "globals")
	got := lintIssues(t, failedValidation(t, out, code))
	if want := []lintIssue{{"global_undefined", 5, "helper"}}; !slices.Equal(got, want) {
		t.Fatalf("issues = %v, want %v", got, want)
	}

	// A global defined in another file, as one build configuration might, counts.
	writeTemplateFixture(t, dir, "src/config.release.lua", "function helper() end\n")
	if out, code := runCompatibilityCommand(t, dir, "validate", "globals"); code != 0 {
		t.Fatalf("defined in another file: exit %d: %s", code, out)
	}
}

func TestValidateReportsParseErrorOnce(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	// supportedOs makes the OS check parse the Lua as well as xml and globals.
	writeCompatibilityFixture(t, dir, []string{"3.4.2"}, nil)
	writeTemplateFixture(t, dir, "src/driver.lua", "function (\n")

	out, code := runCompatibilityCommand(t, dir, "validate")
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
