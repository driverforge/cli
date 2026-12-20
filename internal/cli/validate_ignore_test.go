package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeExclude sets checks.exclude in the project's .driverforge/config.json.
func writeExclude(t *testing.T, dir string, patterns ...string) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"checks": map[string]any{"exclude": patterns}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".driverforge"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".driverforge", "config.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// validationCodes lists a report's issues or warnings as "code@file:line".
func validationCodes(t *testing.T, report map[string]any, key string) []string {
	t.Helper()
	var got []string
	list, _ := report[key].([]any)
	for _, raw := range list {
		issue := raw.(map[string]any)
		file, _ := issue["file"].(string)
		line, _ := issue["line"].(float64)
		got = append(got, fmt.Sprintf("%s@%s:%d", issue["code"], file, int(line)))
	}
	slices.Sort(got)
	return got
}

const ignoreLua = `-- driverforge:ignore-file-names fileWide
print(fileWide)
-- driverforge:ignore-names above -- defined by the debug build
print(above)
print(both, Properties["Missing"]) -- driverforge:ignore-names both driverforge:ignore-xml
print(stale) -- driverforge:ignore-names other
print(1) -- driverforge:ignore-xml
-- driverforge:ignore-file-xml
-- driverforge:ignore-glbals x
print(vendorDefined)
`

const vendoredLua = `vendorDefined = 1
print(hexdump, Properties["Vendor Only"])
`

func TestValidateAppliesIgnoreCommentsAndExclusions(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeTemplateFixture(t, dir, "src/driver.lua", ignoreLua)
	writeTemplateFixture(t, dir, "src/vendor/lib/lib.lua", vendoredLua)
	writeExclude(t, dir, "src/vendor", "src/missing/**")

	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	report := failedValidation(t, out, code)
	if got, want := validationCodes(t, report, "issues"), []string{"name_undefined@src/driver.lua:6"}; !slices.Equal(got, want) {
		t.Errorf("names issues = %v, want %v", got, want)
	}
	// The fixture's driver.xml has an unhandled action, a warning; no
	// property is reported, from the ignores or the excluded file.
	want := []string{
		"action_unhandled@src/driver.xml:7",
		"exclude_unused@.driverforge/config.json:0",
		"ignore_misplaced@src/driver.lua:8",
		"ignore_unknown@src/driver.lua:9",
		"ignore_unused@src/driver.lua:6",
		"ignore_unused@src/driver.lua:7",
		"supported_os_undeclared@:0",
	}
	if got := validationCodes(t, report, "warnings"); !slices.Equal(got, want) {
		t.Errorf("warnings = %v, want %v", got, want)
	}
}

func TestValidateWarnsWhenExcludedCodeNeedsANewerOS(t *testing.T) {
	stubAPIVersions(t)
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "3.3.0", nil)
	writeTemplateFixture(t, dir, "src/driver.lua", "C4:GetDriverConfigInfoById() -- driverforge:ignore-os\nC4:UUID() -- driverforge:ignore-os\n")
	writeTemplateFixture(t, dir, "src/vendor/lib.lua", "C4:GetDriverConfigInfoById()\n")
	writeExclude(t, dir, "src/vendor/*.lua")

	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	report := passedValidation(t, out, code)
	got := validationCodes(t, report, "warnings")
	if !slices.Contains(got, "ignore_unused@src/driver.lua:2") || len(findingsWith(report, "warnings", "api_requires_newer_os")) != 0 {
		t.Errorf("warnings = %v", got)
	}
	var excluded map[string]any
	for _, w := range report["warnings"].([]any) {
		if w := w.(map[string]any); w["code"] == "minimum_os_below_excluded" {
			excluded = w
		}
	}
	if excluded == nil || excluded["since"] != "4.2.0" || !strings.Contains(excluded["message"].(string), "src/vendor/lib.lua(1)") {
		t.Errorf("minimum_os_below_excluded = %v", excluded)
	}
}

func TestValidateRejectsABadExcludePattern(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeExclude(t, dir, "src/[vendor")
	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	if code == 0 || !strings.Contains(out, `"invalid_config"`) {
		t.Fatalf("validate exited %d: %s", code, out)
	}
}

func TestGlobMatch(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"src/vendor", "src/vendor/a/b.lua", true},
		{"src/vendor/*.lua", "src/vendor/a.lua", true},
		{"src/vendor/*.lua", "src/vendor/a/b.lua", false},
		{"src/**/gen_*.lua", "src/a/b/gen_x.lua", true},
		{"src/**/gen_*.lua", "src/gen_x.lua", true},
		{"**/third_party", "src/x/third_party/y.lua", true},
		{"src/vend", "src/vendor/a.lua", false},
	}
	for _, c := range cases {
		if got := globMatch(strings.Split(c.pattern, "/"), strings.Split(c.path, "/")); got != c.want {
			t.Errorf("globMatch(%q, %q) = %v", c.pattern, c.path, got)
		}
	}
}
