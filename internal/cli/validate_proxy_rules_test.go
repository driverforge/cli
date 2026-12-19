package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/driverforge/cli/internal/auth"
	"github.com/driverforge/cli/internal/driverforgeapi"
	"github.com/driverforge/cli/internal/proxyrules"
)

const lockRulesFixture = `{"format":1,"proxy":"lock","title":"Lock","source":{"url":"https://docs.example/lock","revision":"abc"},
"commands":[{"name":"LOCK","url":"https://docs.example/lock#lock","params":[],"required":true},
            {"name":"UNLOCK","url":"https://docs.example/lock#unlock","params":[],"required":true},
            {"name":"SET_AUTO_LOCK_SECONDS","url":"https://docs.example/lock#auto","params":[{"name":"SECONDS","required":false}]}],
"notifications":[{"name":"LOCK_STATUS_CHANGED","url":"https://docs.example/lock#status","params":[{"name":"LOCK_STATUS","required":true},{"name":"MANUAL","required":false}]}]}`

// stubProxyRulesGraph signs in and serves proxyValidationRules from a stub
// graph, counting the requests.
func stubProxyRulesGraph(t *testing.T) *atomic.Int32 {
	t.Helper()
	isolateConfig(t)
	t.Setenv("DRIVERFORGE_CREDENTIALS_BACKEND", "file")
	t.Setenv("DRIVERFORGE_AUTH_URL", "https://auth.example.test")
	if err := auth.Save(auth.Credentials{AccessToken: "tok", Expiry: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		var body struct {
			Variables struct {
				Proxies []string `json:"proxies"`
			} `json:"variables"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		unknown, _ := json.Marshal(slicesWithout(body.Variables.Proxies, "lock"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"proxyValidationRules":{"format":1,"maxAgeSeconds":3600,"rules":[`+lockRulesFixture+`],"unknownProxies":`+string(unknown)+`}}}`)
	}))
	t.Cleanup(graph.Close)
	t.Setenv("DRIVERFORGE_GRAPH_URL", graph.URL)
	previous := proxyRulesFetcher
	proxyRulesFetcher = func() proxyrules.Fetcher { return driverforgeapi.New() }
	t.Cleanup(func() { proxyRulesFetcher = previous })
	return &hits
}

func slicesWithout(values []string, drop string) []string {
	kept := []string{}
	for _, v := range values {
		if v != drop {
			kept = append(kept, v)
		}
	}
	return kept
}

func TestValidateChecksProxyCommandsAndNotifications(t *testing.T) {
	hits := stubProxyRulesGraph(t)
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "3.3.0", []string{"lock", "relay"})
	xml := strings.Replace(xmlV1, "<devicedata>", `<devicedata><proxies qty="2"><proxy>lock</proxy><proxy>relay</proxy></proxies>`, 1)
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
	unhandled := got["warnings:proxy_command_unhandled"]
	if unhandled["name"] != "UNLOCK" || unhandled["url"] != "https://docs.example/lock#unlock" || unhandled["proxy"] != "lock" {
		t.Errorf("unhandled command = %v", unhandled)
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

	// A second run inside the rules' max age reads them from the cache.
	runCompatibilityCommand(t, dir, "build", "--dry-run")
	if hits.Load() != 1 {
		t.Errorf("graph requests = %d, want 1", hits.Load())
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

type rejectingProxyRules struct{}

func (rejectingProxyRules) ProxyValidationRules(context.Context, string, []string) (driverforgeapi.ProxyValidationRules, error) {
	return driverforgeapi.ProxyValidationRules{}, &driverforgeapi.GraphError{Message: `Cannot query field "proxyValidationRules" on type "Query".`, Code: "GRAPHQL_VALIDATION_FAILED"}
}

// The service rejecting the query is a bug, reported quietly; it mustn't stop
// the build, so the check is skipped.
func TestBuildSkipsTheProxyCheckWhenRulesAreRejected(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	restore := proxyRulesFetcher
	proxyRulesFetcher = func() proxyrules.Fetcher { return rejectingProxyRules{} }
	t.Cleanup(func() { proxyRulesFetcher = restore })
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "3.3.0", []string{"lock"})
	out, code := runCompatibilityCommand(t, dir, "build", "--dry-run")
	unavailable := findingsWith(passedValidation(t, out, code), "warnings", "proxy_rules_unavailable")
	if len(unavailable) != 1 || !strings.Contains(unavailable[0]["message"].(string), "couldn't provide the proxy rules") {
		t.Fatalf("warnings: %s", out)
	}
	if strings.Contains(out, "proxyValidationRules") {
		t.Errorf("the internal error reached the output: %s", out)
	}
}

// A proxy without rules is Driverforge's gap, not the driver's problem: a
// build doesn't list it among the results.
func TestValidateTextTipsAboutProxiesWithoutRules(t *testing.T) {
	stubProxyRulesGraph(t)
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
