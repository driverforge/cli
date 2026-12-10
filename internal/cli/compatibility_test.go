package cli

import (
	"bytes"
	"fmt"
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

func TestBuildStampsMinimumOSAndWarnsOnMismatch(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, []string{"4.3.2", "3.10.0", "3.4.2"}, nil)
	xml := strings.Replace(xmlV1, "<devicedata>", "<devicedata><minimum_os_version>4.0.0</minimum_os_version>", 1)
	writeTemplateFixture(t, dir, "src/driver.xml", xml)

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
	if err != nil || compat.MinimumOS != "3.4.2" {
		t.Fatalf("packaged minimum = %+v, %v", compat, err)
	}
	warnings := doc["warnings"].([]any)
	if len(warnings) != 1 || !strings.Contains(fmt.Sprint(warnings[0]), "source minimum_os_version 4.0.0") {
		t.Fatalf("build warnings = %v", warnings)
	}
	source, err := os.ReadFile(filepath.Join(dir, "src", "driver.xml"))
	if err != nil || string(source) != xml {
		t.Fatalf("authored driver.xml changed: %s, %v", source, err)
	}
	out, code = runCompatibilityCommand(t, dir, "build", "--warnings-as-errors")
	if code == 0 || !strings.Contains(out, "build_failed") {
		t.Fatalf("warnings-as-errors exited %d: %s", code, out)
	}
}

func TestValidateReportsProxySetAndUnguardedCalls(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, []string{"3.4.2", "4.3.2"}, []string{"receiver"})
	xml := strings.Replace(xmlV1, "<devicedata>", "<devicedata><proxies qty=\"1\"><proxy>light_v2</proxy></proxies>", 1)
	writeTemplateFixture(t, dir, "src/driver.xml", xml)
	writeTemplateFixture(t, dir, "src/driver.lua", `if C4.GetDriverConfigInfoById then
    C4:GetDriverConfigInfoById()
end
C4:GetDriverConfigInfoById() -- driverforge:ignore-os
C4:GetDriverConfigInfoById()
LUA_ACTION = { A = function() end }
`)
	out, code := runCompatibilityCommand(t, dir, "validate")
	report := failedValidation(t, out, code)
	issues := report["issues"].([]any)
	if len(issues) != 3 {
		t.Fatalf("issues = %v", issues)
	}
	problem := issues[2].(map[string]any)
	if problem["call"] != "C4:GetDriverConfigInfoById" || problem["since"] != "4.2.0" {
		t.Errorf("call diagnostic = %v", problem)
	}
	if problem["line"] != float64(5) || problem["file"] != "src/driver.lua" {
		t.Errorf("source location = %v", problem)
	}
	out, code = runCompatibilityCommand(t, dir, "validate", "os")
	report = failedValidation(t, out, code)
	if len(report["issues"].([]any)) != 1 {
		t.Fatalf("OS-only issues = %v", report["issues"])
	}
	writeTemplateFixture(t, dir, "src/driver.lua", "C4:GetDriverConfigInfo()\n")
	out, code = runCompatibilityCommand(t, dir, "validate", "os")
	if code != 0 || !strings.Contains(out, "older_os_possible") {
		t.Fatalf("older OS advisory exited %d: %s", code, out)
	}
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
	writeCompatibilityFixture(t, dir, []string{"4.3.2"}, nil)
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

func writeCompatibilityFixture(t *testing.T, dir string, versions, proxies []string) {
	t.Helper()
	data, err := driverforgeconfig.Marshal(driverforgeconfig.Config{
		Compatibility: driverforgeconfig.Compatibility{SupportedOS: versions, Proxies: proxies},
		Org:           "acme", Project: driverforgeconfig.Project{Slug: "test"}, Versioning: "integer",
	})
	if err != nil {
		t.Fatal(err)
	}
	writeTemplateFixture(t, dir, ".driverforge/config.json", string(data))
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
