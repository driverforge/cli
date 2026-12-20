package cli

import (
	"bytes"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

func TestBuildPackagesAuthoredMinimumOS(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "4.0.0", nil)
	source, err := os.ReadFile(filepath.Join(dir, "src", "driver.xml"))
	if err != nil {
		t.Fatal(err)
	}

	out, _, code := run(t, dir, "build")
	if code != 0 {
		t.Fatalf("build exited %d: %s", code, out)
	}
	doc := decode(t, out)
	data, err := readC4zEntry(doc["artifact"].(string), "driver.xml")
	if err != nil {
		t.Fatal(err)
	}
	compat, err := driverxml.ReadCompatibility(data)
	if err != nil || compat.MinimumOS != "4.0.0" {
		t.Fatalf("packaged minimum = %+v, %v", compat, err)
	}
	if warnings, _ := doc["warnings"].([]any); len(warnings) != 0 {
		t.Fatalf("build warnings = %v", warnings)
	}
	after, err := os.ReadFile(filepath.Join(dir, "src", "driver.xml"))
	if err != nil || string(after) != string(source) {
		t.Fatalf("authored driver.xml changed: %s, %v", after, err)
	}
}

func TestValidateReportsDeclaredProxiesAndUnguardedCalls(t *testing.T) {
	stubAPIVersions(t)
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "3.4.2", []string{"light_v2"})
	writeTemplateFixture(t, dir, "src/driver.lua", `if C4.GetDriverConfigInfoById then
    C4:GetDriverConfigInfoById()
end
C4:GetDriverConfigInfoById() -- driverforge:ignore-os
C4:GetDriverConfigInfoById()
LUA_ACTION = { A = function() end }
`)
	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	report := passedValidation(t, out, code)
	if fmt.Sprint(report["declared_proxies"]) != "[light_v2]" {
		t.Errorf("declared_proxies = %v", report["declared_proxies"])
	}

	// A call newer than the minimum is a warning: it fails only on older
	// controllers.
	out, code = runCompatibilityCommand(t, dir, "build", "--dry-run")
	report = passedValidation(t, out, code)
	calls := findingsWith(report, "warnings", "api_requires_newer_os")
	if len(calls) != 1 {
		t.Fatalf("warnings = %v", report["warnings"])
	}
	problem := calls[0]
	if problem["call"] != "C4:GetDriverConfigInfoById" || problem["since"] != "4.2.0" {
		t.Errorf("call diagnostic = %v", problem)
	}
	if problem["line"] != float64(5) || problem["file"] != "src/driver.lua" {
		t.Errorf("source location = %v", problem)
	}
	writeTemplateFixture(t, dir, "src/driver.lua", "C4:GetDriverConfigInfo()\n")
	out, code = runCompatibilityCommand(t, dir, "build", "--dry-run")
	if code != 0 || !strings.Contains(out, "older_os_possible") {
		t.Fatalf("older OS advisory exited %d: %s", code, out)
	}
}

func TestValidateChecksCallsAgainstDriverXMLMinimumOS(t *testing.T) {
	stubAPIVersions(t)
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "3.3.0", []string{})
	writeTemplateFixture(t, dir, "src/driver.lua", "C4:GetDriverConfigInfoById()\n")

	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	report := passedValidation(t, out, code)
	if report["minimum_os"] != "3.3.0" {
		t.Errorf("minimum_os = %v", report["minimum_os"])
	}
	if calls := findingsWith(report, "warnings", "api_requires_newer_os"); len(calls) != 1 {
		t.Fatalf("warnings = %v", report["warnings"])
	}
}

func TestValidateTreatsTheSDKsNeedsAsTheFloor(t *testing.T) {
	stubAPIVersions(t)
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "2.0.0", []string{})
	// The SDK needs 3.3.0 (C4:UUID), and its unknown-version call is its own.
	writeTemplateFixture(t, dir, "src/vendor/driverforge-sdk.lua", "local id = C4:UUID('RANDOM')\nC4:NotARealCall()\n")
	// 2.8.0 is fine on the SDK's floor; 4.2.0 isn't.
	writeTemplateFixture(t, dir, "src/driver.lua", "C4:GetDriverConfigInfo('name')\nC4:GetDriverConfigInfoById()\n")

	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	report := passedValidation(t, out, code)
	if report["sdk_minimum_os"] != "3.3.0" {
		t.Errorf("sdk_minimum_os = %v", report["sdk_minimum_os"])
	}
	floors, calls := findingsWith(report, "warnings", "minimum_os_below_sdk"), findingsWith(report, "warnings", "api_requires_newer_os")
	if len(floors) != 1 || len(calls) != 1 {
		t.Fatalf("warnings = %v", report["warnings"])
	}
	floor, call := floors[0], calls[0]
	if floor["code"] != "minimum_os_below_sdk" || floor["file"] != "src/driver.xml" || floor["since"] != "3.3.0" {
		t.Errorf("floor issue = %v", floor)
	}
	if call["call"] != "C4:GetDriverConfigInfoById" || call["file"] != "src/driver.lua" ||
		!strings.Contains(call["message"].(string), "OS 3.3.0, the oldest the Driverforge SDK runs on") {
		t.Errorf("call issue = %v", call)
	}
	if strings.Contains(out, "driverforge-sdk.lua") {
		t.Errorf("reported SDK lines: %s", out)
	}

	// At or above the SDK's floor, the SDK says nothing.
	writeTemplateFixture(t, dir, "src/driver.xml", xmlV1)
	writeCompatibilityFixture(t, dir, "4.2.0", []string{})
	out, code = runCompatibilityCommand(t, dir, "build", "--dry-run")
	if code != 0 || strings.Contains(out, "sdk_minimum_os") || strings.Contains(out, "driverforge-sdk.lua") {
		t.Fatalf("validate at 4.2.0 exited %d: %s", code, out)
	}
}

func TestValidateSummarisesUndocumentedCalls(t *testing.T) {
	stubAPIVersions(t)
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "3.3.0", nil)
	writeTemplateFixture(t, dir, "src/driver.lua", "C4:NotDocumentedB()\nC4:NotDocumentedA()\nC4:NotDocumentedB()\n")

	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	unknown := findingsWith(passedValidation(t, out, code), "warnings", "os_version_unknown")
	if len(unknown) != 1 || fmt.Sprint(unknown[0]["calls"]) != "[C4:NotDocumentedA C4:NotDocumentedB]" ||
		!strings.HasPrefix(unknown[0]["message"].(string), "2 DriverWorks calls have no documented introduction version") {
		t.Fatalf("os_version_unknown = %v", unknown)
	}
}

func TestBuildDryRunTextNamesSkippedChecksWithFindings(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "text")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "", []string{})
	writeTemplateFixture(t, dir, "src/driver.lua", "LUA_ACTION = { A = function() end }\nprint(missing)\n")

	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	if code != 1 {
		t.Fatalf("dry run exited %d:\n%s", code, out)
	}
	flat := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{
		`Names results: ✗ src/driver.lua(2): error name_undefined: "missing" isn't defined here`,
		"💡 To check DriverWorks calls against the oldest Control4 OS the driver runs on, set <minimum_os_version>3.3.0</minimum_os_version> in driver.xml",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// passedValidation is the report of a validate run that found no errors.
func passedValidation(t *testing.T, out string, code int) map[string]any {
	t.Helper()
	if code != 0 {
		t.Fatalf("validate exited %d: %s", code, out)
	}
	doc := decode(t, out)
	if checks, ok := doc["checks"].(map[string]any); ok {
		return checks // a build's report
	}
	return doc
}

// findingsWith returns a report's warnings or issues with the given code.
func findingsWith(report map[string]any, key, code string) []map[string]any {
	var out []map[string]any
	for _, raw := range report[key].([]any) {
		if finding := raw.(map[string]any); finding["code"] == code {
			out = append(out, finding)
		}
	}
	return out
}

func failedValidation(t *testing.T, out string, code int) map[string]any {
	t.Helper()
	if code == 0 {
		t.Fatalf("validate unexpectedly succeeded: %s", out)
	}
	failure := decode(t, out)["error"].(map[string]any)
	if failure["code"] != codeValidationFailed {
		t.Fatalf("error = %v", failure)
	}
	return failure["details"].(map[string]any)["validation"].(map[string]any)
}

func TestDeployRefusesOlderControllerUnlessForced(t *testing.T) {
	hits := setupCompatibilityAgent(t)
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "4.3.2", nil)
	t.Setenv("DRIVERFORGE_OUTPUT", "json")

	out, code := runCompatibilityCommand(t, dir, "deploy")
	if code == 0 || !strings.Contains(out, "the controller runs 3.3.1") {
		t.Fatalf("deploy exited %d: %s", code, out)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("uploaded despite OS refusal, hits = %d", got)
	}
	out, code = runCompatibilityCommand(t, dir, "deploy", "--force")
	if code != 0 || hits.Load() != 1 {
		t.Fatalf("forced deploy exited %d, uploaded %d times: %s", code, hits.Load(), out)
	}
}

func setupCompatibilityAgent(t *testing.T) *atomic.Int32 {
	t.Helper()
	var hits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true,"agentVersion":"0.1.0","controllerVersion":"3.3.1.640622-res","protocol":5,"capabilities":["deploy"]}`)
	})
	mux.HandleFunc("/deploy", func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		_, _ = fmt.Fprintf(w, `{"ok":true,"structuralHash":%q}`, req.Header.Get("X-Driver-Structural-Hash"))
	})
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)
	setupSyncEnv(t, server)
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"deployableDevices":[{"id":"d1","status":"ACTIVE"}]}}`)
	}))
	t.Cleanup(graph.Close)
	t.Setenv("DRIVERFORGE_GRAPH_URL", graph.URL)
	return &hits
}

// writeCompatibilityFixture initialises the project and declares, in
// src/driver.xml, its minimum Control4 OS when minimumOS is set and its
// proxies when proxies is non-nil.
func writeCompatibilityFixture(t *testing.T, dir string, minimumOS string, proxies []string) {
	t.Helper()
	data, err := driverforgeconfig.Marshal(driverforgeconfig.Config{
		Org: "acme", Project: driverforgeconfig.Project{Slug: "test"}, Versioning: "integer",
	})
	if err != nil {
		t.Fatal(err)
	}
	writeTemplateFixture(t, dir, ".driverforge/config.json", string(data))
	path := filepath.Join(dir, "src", "driver.xml")
	xml, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if minimumOS != "" {
		if xml, err = driverxml.WriteMinimumOS(xml, minimumOS); err != nil {
			t.Fatal(err)
		}
	}
	if len(proxies) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, `<proxies qty="%d">`, len(proxies))
		for _, proxy := range proxies {
			fmt.Fprintf(&b, "<proxy>%s</proxy>", proxy)
		}
		b.WriteString("</proxies>")
		xml = []byte(strings.Replace(string(xml), "<devicedata>", "<devicedata>"+b.String(), 1))
	}
	writeTemplateFixture(t, dir, "src/driver.xml", string(xml))
}

func runCompatibilityCommand(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	root := newRootCmd()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs(append([]string{"--no-update-check", "--project-dir", dir}, args...))
	if _, err := root.ExecuteC(); err != nil {
		code := writeFailure(&stdout, &stderr, err)
		return stdout.String(), code
	}
	return stdout.String(), 0
}

// recordedProgress captures what a run reports to its frame.
type recordedProgress struct{ events []string }

func (r *recordedProgress) Step(label string) { r.events = append(r.events, "step "+label) }
func (r *recordedProgress) Logf(format string, a ...any) {
	r.events = append(r.events, "log "+fmt.Sprintf(format, a...))
}
func (r *recordedProgress) Warnf(format string, a ...any) {
	r.events = append(r.events, "warn "+fmt.Sprintf(format, a...))
}
func (r *recordedProgress) Row(key, val string) {
	r.events = append(r.events, "row "+ansi.Strip(key)+": "+val)
}

func TestValidateReportsEachCheckAsItRuns(t *testing.T) {
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "", []string{})
	writeTemplateFixture(t, dir, "src/driver.lua", "LUA_ACTION = { A = function() end }\nprint(MISSING)\n")
	proj, err := requireProjectManifest(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := driverforgeconfig.Load(proj.Dir)
	if err != nil {
		t.Fatal(err)
	}
	var progress recordedProgress
	report, err := runValidation(t.Context(), proj, cfg, validationChecks{proxies: true, os: true, xml: true, names: true}, &progress)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"step Checking proxies…",
		"row proxies: ✓ passed · driver.xml declares none",
		"log proxies           [PASS]",
		"step Checking OS compatibility…",
		"row OS compatibility: – skipped · no minimum Control4 OS declared",
		"warn OS compatibility  [SKIP]",
		"step Checking driver.xml…",
		"row driver.xml: ✓ passed",
		"log driver.xml        [PASS]",
		"step Checking names…",
		"row names: ✗ 1 problem",
		"log names             [FAIL]",
	}
	if strings.Join(progress.events, "\n") != strings.Join(want, "\n") {
		t.Fatalf("progress =\n%s\nwant\n%s", strings.Join(progress.events, "\n"), strings.Join(want, "\n"))
	}
	if report.Valid || validationHeadline(report) != "Driver checks failed" {
		t.Errorf("valid = %v, headline = %q", report.Valid, validationHeadline(report))
	}
}
