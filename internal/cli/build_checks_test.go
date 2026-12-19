package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixture's driver.xml declares action A; handling it leaves the Lua's
// own findings.
const (
	handlesA     = "LUA_ACTION = { A = function() end }\n"
	undefinedLua = handlesA + "print(missing)\n"
)

func packaged(t *testing.T, dir string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, "dist", "test.c4z"))
	return err == nil
}

func TestBuildFailsOnCheckErrors(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeTemplateFixture(t, dir, "src/driver.lua", undefinedLua)

	out, code := runCompatibilityCommand(t, dir, "build")
	report := failedValidation(t, out, code)
	if got := validationCodes(t, report, "issues"); len(got) != 1 || got[0] != "name_undefined@src/driver.lua:2" {
		t.Errorf("issues = %v", got)
	}
	if packaged(t, dir) {
		t.Error("a build with check errors packaged")
	}
}

func TestBuildPackagesWithCheckWarnings(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	// Action A is declared but not handled yet: a warning.
	writeTemplateFixture(t, dir, "src/driver.lua", "print('hi')\n")

	out, code := runCompatibilityCommand(t, dir, "build")
	if code != 0 {
		t.Fatalf("build exited %d: %s", code, out)
	}
	checks := decode(t, out)["checks"].(map[string]any)
	if got := validationCodes(t, checks, "warnings"); !strings.Contains(strings.Join(got, " "), "action_unhandled@src/driver.xml:7") {
		t.Errorf("warnings = %v", got)
	}
	if issues := checks["issues"].([]any); len(issues) != 0 {
		t.Errorf("issues = %v", issues)
	}
	if !packaged(t, dir) {
		t.Error("a build with only warnings didn't package")
	}

	out, code = runCompatibilityCommand(t, dir, "build", "--warnings-as-errors")
	if code == 0 || !strings.Contains(out, `"validation_failed"`) {
		t.Fatalf("--warnings-as-errors exited %d: %s", code, out)
	}
}

func TestBuildSkipsChecksWhenAsked(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeTemplateFixture(t, dir, "src/driver.lua", undefinedLua)
	t.Cleanup(func() { flagNoChecks = false })

	out, code := runCompatibilityCommand(t, dir, "build", "--no-checks")
	if code != 0 {
		t.Fatalf("build exited %d: %s", code, out)
	}
	if checks := decode(t, out)["checks"]; checks != nil {
		t.Errorf("checks ran: %v", checks)
	}
}

func TestBuildTextListsCheckFindingsLikeValidate(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "text")
	dir := writeBuildableProject(t)
	writeTemplateFixture(t, dir, "src/driver.lua", undefinedLua)

	out, code := runCompatibilityCommand(t, dir, "build")
	if code == 0 {
		t.Fatalf("build passed: %s", out)
	}
	flat := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{"Names results:", `✗ src/driver.lua(2): error name_undefined: "missing" isn't defined here`} {
		if !strings.Contains(flat, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestBuildDryRunBuildsWithoutKeepingAnything(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeTemplateFixture(t, dir, "src/driver.lua", handlesA)
	writeTemplateFixture(t, dir, "src/manifest.c4zproj", `<Driver type="c4z" name="test">
  <Items>
    <Item type="file" name="driver.xml"/>
    <Item type="file" name="driver.lua"/>
  </Items>
  <PrepackageCommands><PrepackageCommand>touch pre.txt</PrepackageCommand></PrepackageCommands>
  <PostpackageCommands><PostpackageCommand>touch post.txt</PostpackageCommand></PostpackageCommands>
</Driver>`)
	before, err := os.ReadFile(filepath.Join(dir, "src", "driver.xml"))
	if err != nil {
		t.Fatal(err)
	}

	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run", "--version", "2026121401")
	if code != 0 {
		t.Fatalf("dry run exited %d: %s", code, out)
	}
	doc := decode(t, out)
	if doc["artifact"] != nil || doc["dry_run"] != true || doc["version"] != "2026121401" {
		t.Errorf("result = %v", doc)
	}
	if _, err := os.Stat(filepath.Join(dir, "dist")); !os.IsNotExist(err) {
		t.Errorf("dist exists after a dry run: %v", err)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "src", "driver.xml")); string(after) != string(before) {
		t.Error("a dry run persisted the version")
	}
	// Prepackage commands can make files the build needs; postpackage ones
	// act on an artifact a dry run doesn't keep.
	if _, err := os.Stat(filepath.Join(dir, "src", "pre.txt")); err != nil {
		t.Errorf("prepackage didn't run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "src", "post.txt")); !os.IsNotExist(err) {
		t.Errorf("postpackage ran: %v", err)
	}
}

func TestBuildDryRunFailsWhereTheBuildWould(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeTemplateFixture(t, dir, "src/driver.lua", handlesA)
	// The checks pass; packaging can't find a file the manifest lists.
	writeTemplateFixture(t, dir, "src/manifest.c4zproj", `<Driver type="c4z" name="test">
  <Items>
    <Item type="file" name="driver.xml"/>
    <Item type="file" name="driver.lua"/>
    <Item type="file" name="missing.lua"/>
  </Items>
</Driver>`)
	if out, code := runCompatibilityCommand(t, dir, "build", "--dry-run"); code == 0 {
		t.Fatalf("dry run passed: %s", out)
	}
}
