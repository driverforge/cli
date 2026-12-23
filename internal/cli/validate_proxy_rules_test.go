package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/driverforge/cli/internal/definitions"
	"github.com/driverforge/cli/internal/proxyrules"
	"github.com/driverforge/cli/pkg/c4api"
)

// testAPIVersions is a snapshot of the API versions table the Control4
// definitions publish.
func testAPIVersions(t *testing.T) c4api.VersionTable {
	t.Helper()
	data, err := os.ReadFile("testdata/api-versions.json")
	if err != nil {
		t.Fatal(err)
	}
	var v c4api.VersionTable
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

const lockRulesFixture = `{"proxy":"lock","title":"Lock","source":{"url":"https://docs.example/lock","revision":"abc"},
"commands":[{"name":"LOCK","url":"https://docs.example/lock#lock","params":[]},
            {"name":"UNLOCK","url":"https://docs.example/lock#unlock","params":[]},
            {"name":"SET_AUTO_LOCK_SECONDS","url":"https://docs.example/lock#auto","params":[{"name":"SECONDS","required":false}],
             "capabilities":[{"capability":"auto_lock_time_values","kind":"values","evidence":"SECONDS: From: <auto_lock_time_values> capability."}]}],
"notifications":[{"name":"LOCK_STATUS_CHANGED","url":"https://docs.example/lock#status","params":[{"name":"LOCK_STATUS","required":true},{"name":"MANUAL","required":false}]}]}`

// stubDefinitions serves Control4 definitions with the lock rules, counting
// the loads and recording the pin each asks for.
func stubDefinitions(t *testing.T) (*atomic.Int32, *[]string) {
	t.Helper()
	var lock proxyrules.Rules
	if err := json.Unmarshal([]byte(lockRulesFixture), &lock); err != nil {
		t.Fatal(err)
	}
	api := testAPIVersions(t)
	var loads atomic.Int32
	var pins []string
	previous := loadDefinitions
	loadDefinitions = func(_ context.Context, platform, pin string) (definitions.Loaded, error) {
		loads.Add(1)
		pins = append(pins, pin)
		d := &definitions.Definitions{Format: definitions.Format, Platform: platform, Proxies: []proxyrules.Rules{lock}, API: api}
		return definitions.Loaded{Definitions: d, Version: "2026121601"}, nil
	}
	t.Cleanup(func() { loadDefinitions = previous })
	return &loads, &pins
}

// stubAPIVersions serves Control4 definitions with the API versions table
// and no proxy rules, for the OS check.
func stubAPIVersions(t *testing.T) {
	t.Helper()
	api := testAPIVersions(t)
	previous := loadDefinitions
	loadDefinitions = func(_ context.Context, platform, _ string) (definitions.Loaded, error) {
		d := &definitions.Definitions{Format: definitions.Format, Platform: platform, API: api}
		return definitions.Loaded{Definitions: d, Version: "2026121601"}, nil
	}
	t.Cleanup(func() { loadDefinitions = previous })
}

// Offline with nothing cached, the OS check still reads the minimum OS but
// can't check the calls, and says so.
func TestBuildSkipsTheCallCheckWithoutDefinitions(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "3.0.0", nil)
	writeTemplateFixture(t, dir, "src/driver.lua", "C4:GetDriverConfigInfoById(1, 'x')\n")
	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	report := passedValidation(t, out, code)
	if report["minimum_os"] != "3.0.0" {
		t.Errorf("minimum_os = %v: %s", report["minimum_os"], out)
	}
	skipped := findingsWith(report, "warnings", "api_versions_unavailable")
	if len(skipped) != 1 || !strings.Contains(skipped[0]["message"].(string), "none are cached") {
		t.Fatalf("warnings: %s", out)
	}
	if strings.Contains(out, "C4:GetDriverConfigInfoById") {
		t.Errorf("a call was checked without a versions table: %s", out)
	}
}

func TestAPIVersionsFailsWithoutDefinitions(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	out, code := runCompatibilityCommand(t, t.TempDir(), "api-versions")
	if code == 0 || !strings.Contains(out, `"definitions_unavailable"`) {
		t.Fatalf("api-versions exited %d: %s", code, out)
	}
}

func TestValidateChecksProxyCommandsAndNotifications(t *testing.T) {
	loads, pins := stubDefinitions(t)
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "3.3.0", []string{"lock", "relay"})
	xml := strings.Replace(xmlV1, "<devicedata>", `<devicedata><proxies qty="2"><proxy>lock</proxy><proxy>relay</proxy></proxies>
<capabilities><auto_lock_time_values>10,30</auto_lock_time_values></capabilities>`, 1)
	writeTemplateFixture(t, dir, "src/driver.xml", xml)
	writeTemplateFixture(t, dir, "src/driver.lua", `PRX_CMD = {}
function PRX_CMD.LOCK() end
function ReceivedFromProxy(binding, command, params)
    if PRX_CMD[command] then PRX_CMD[command](params) end
end
C4:SendToProxy(5001, "LOCK_STATUS_CHANGED", { LOCK_STATUS = "locked" })
C4:SendToProxy(5001, "LOCK_STATUS_CHANGED", { MANUAL = true })
C4:SendToProxy(5001, "JAMMED", {})
C4:SendToProxy(1, "LOCK_STATUS_CHANGED", {})
C4:SendToProxy(5001, "BATTERY", {}) -- driverforge:ignore-proxy
`)
	// Every proxy finding is a warning: what's left to implement.
	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	report := passedValidation(t, out, code)
	got := map[string]map[string]any{}
	for _, list := range []string{"issues", "warnings"} {
		for _, entry := range report[list].([]any) {
			issue := entry.(map[string]any)
			got[list+":"+issue["code"].(string)] = issue
		}
	}
	// UNLOCK is unhandled too, but no capability brings it: only what a
	// declared capability promises is a finding, reported where it's declared.
	unhandled := got["warnings:proxy_command_unhandled"]
	want := map[string]any{"name": "SET_AUTO_LOCK_SECONDS", "url": "https://docs.example/lock#auto", "proxy": "lock", "file": "src/driver.xml", "line": float64(2)}
	for key, value := range want {
		if unhandled[key] != value {
			t.Errorf("unhandled command %s = %v, want %v", key, unhandled[key], value)
		}
	}
	if missing := got["warnings:proxy_notification_param_missing"]; missing["line"] != float64(7) || missing["file"] != "src/driver.lua" {
		t.Errorf("missing param = %v", missing)
	}
	if unknown := got["warnings:proxy_rules_unknown"]; unknown["proxy"] != "relay" {
		t.Errorf("unknown proxy = %v", unknown)
	}
	proxyFindings := 0
	for key := range got {
		if strings.HasPrefix(key, "warnings:proxy_") || strings.HasPrefix(key, "issues:proxy_") {
			proxyFindings++
		}
	}
	// JAMMED may be the driver's own notification, and binding 1 is a
	// connection, so neither is a finding.
	if proxyFindings != 3 {
		t.Errorf("findings = %v", got)
	}
	coverage := report["proxy_rules"].([]any)[0].(map[string]any)
	if coverage["commands"] != float64(3) || coverage["handled"] != float64(1) {
		t.Errorf("coverage = %v", coverage)
	}

	// The proxy and OS checks share one load, of the project's pin.
	if loads.Load() != 1 || (*pins)[0] != "" {
		t.Errorf("loads = %d, pins = %v", loads.Load(), *pins)
	}

	// CI that requires full conformance fails on what's left to implement.
	out, code = runCompatibilityCommand(t, dir, "build", "--dry-run", "--warnings-as-errors")
	if report := failedValidation(t, out, code); len(findingsWith(report, "warnings", "proxy_command_unhandled")) != 1 {
		t.Errorf("--warnings-as-errors report = %v", report)
	}
}

func TestValidateWarnsWhenProxyRulesUnavailable(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "3.3.0", []string{"lock"})
	xml := strings.Replace(xmlV1, "<devicedata>", `<devicedata><proxies qty="1"><proxy>lock</proxy></proxies>`, 1)
	writeTemplateFixture(t, dir, "src/driver.xml", xml)
	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	if code != 0 || !strings.Contains(out, `"proxy_rules_unavailable"`) {
		t.Fatalf("validate exited %d: %s", code, out)
	}
}

// A release that fails verification is a bug, reported quietly; it mustn't
// stop the build, so the check is skipped.
func TestBuildSkipsTheProxyCheckWhenDefinitionsCantBeRead(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	previous := loadDefinitions
	loadDefinitions = func(context.Context, string, string) (definitions.Loaded, error) {
		return definitions.Loaded{}, errors.New("definitions: checksum mismatch")
	}
	t.Cleanup(func() { loadDefinitions = previous })
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "3.3.0", []string{"lock"})
	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	unavailable := findingsWith(passedValidation(t, out, code), "warnings", "proxy_rules_unavailable")
	if len(unavailable) != 1 || !strings.Contains(unavailable[0]["message"].(string), "the Control4 definitions couldn't be read") {
		t.Fatalf("warnings: %s", out)
	}
	if strings.Contains(out, "checksum") {
		t.Errorf("the internal error reached the output: %s", out)
	}
}

// A proxy without rules is Driverforge's gap, not the driver's problem: a
// build doesn't list it among the results.
func TestValidateTextTipsAboutProxiesWithoutRules(t *testing.T) {
	stubDefinitions(t)
	t.Setenv("DRIVERFORGE_OUTPUT", "text")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "3.3.0", []string{"lock", "relay"})
	writeTemplateFixture(t, dir, "src/driver.lua", `PRX_CMD = { LOCK = true, UNLOCK = true }
function ReceivedFromProxy(binding, command, params) return PRX_CMD[command] end
LUA_ACTION = { A = function() end }
`)
	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	if code != 0 {
		t.Fatalf("validate exited %d: %s", code, out)
	}
	if strings.Contains(out, "results:") || strings.Contains(out, "warning proxy_rules_unknown") {
		t.Errorf("the gap is listed as a result:\n%s", out)
	}
}
