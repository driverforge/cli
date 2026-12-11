package cli

import (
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
	writeCompatibilityFixture(t, dir, []string{"3.3.0"}, []string{"lock", "relay"})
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
C4:SendToProxy(5001, "BATTERY", {}) -- driverforge:ignore-proxy
`)
	out, code := runCompatibilityCommand(t, dir, "validate", "proxies")
	report := failedValidation(t, out, code)
	got := map[string]map[string]any{}
	for _, list := range []string{"issues", "warnings"} {
		for _, entry := range report[list].([]any) {
			issue := entry.(map[string]any)
			got[list+":"+issue["code"].(string)] = issue
		}
	}
	unhandled := got["issues:proxy_command_unhandled"]
	if unhandled["name"] != "UNLOCK" || unhandled["url"] != "https://docs.example/lock#unlock" || unhandled["proxy"] != "lock" {
		t.Errorf("unhandled command = %v", unhandled)
	}
	if missing := got["issues:proxy_notification_param_missing"]; missing["line"] != float64(7) || missing["file"] != "src/driver.lua" {
		t.Errorf("missing param = %v", missing)
	}
	if undocumented := got["warnings:proxy_notification_undocumented"]; undocumented["name"] != "JAMMED" {
		t.Errorf("undocumented notification = %v", undocumented)
	}
	if unknown := got["warnings:proxy_rules_unknown"]; unknown["proxy"] != "relay" {
		t.Errorf("unknown proxy = %v", unknown)
	}
	if len(got) != 4 {
		t.Errorf("findings = %v", got)
	}
	coverage := report["proxy_rules"].([]any)[0].(map[string]any)
	if coverage["commands"] != float64(3) || coverage["handled"] != float64(1) {
		t.Errorf("coverage = %v", coverage)
	}

	// A second run inside the rules' max age reads them from the cache.
	runCompatibilityCommand(t, dir, "validate", "proxies")
	if hits.Load() != 1 {
		t.Errorf("graph requests = %d, want 1", hits.Load())
	}
}

func TestValidateWarnsWhenProxyRulesUnavailable(t *testing.T) {
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, []string{"3.3.0"}, []string{"lock"})
	xml := strings.Replace(xmlV1, "<devicedata>", `<devicedata><proxies qty="1"><proxy>lock</proxy></proxies>`, 1)
	writeTemplateFixture(t, dir, "src/driver.xml", xml)
	out, code := runCompatibilityCommand(t, dir, "validate", "proxies")
	if code != 0 || !strings.Contains(out, `"proxy_rules_unavailable"`) {
		t.Fatalf("validate exited %d: %s", code, out)
	}
}
