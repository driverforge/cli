package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/driverforge/cli/internal/auth"
	"github.com/driverforge/cli/internal/driverforgeapi"
	"github.com/driverforge/cli/internal/orgctx"
	"github.com/driverforge/cli/internal/telemetryread"
)

// fakeGraph answers the telemetry readers' graph operations and records the
// variables each telemetry query was sent.
type fakeGraph struct {
	mu      sync.Mutex
	logs    []map[string]any // what the logs query returns
	logByID map[string]map[string]any
	fail    string // when set, telemetry queries fail with this GraphQL error
	vars    []map[string]any
	// lastSeen is when each device was last heard from, by name; unset is
	// a moment ago.
	lastSeen map[string]time.Time
	// group is the error group errorGroupByFingerprint returns, by
	// fingerprint.
	group map[string]map[string]any
}

func (g *fakeGraph) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		g.mu.Lock()
		defer g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		reply := func(data any) { _ = json.NewEncoder(w).Encode(map[string]any{"data": data}) }
		q := req.Query
		switch {
		case strings.Contains(q, "myOrganizations"):
			reply(map[string]any{"myOrganizations": []map[string]any{{"id": "org-1", "name": "Acme", "slug": "acme"}}})
		case strings.Contains(q, "myProjects"):
			reply(map[string]any{"myProjects": []map[string]any{{"id": "proj-1", "name": "Smart TV", "slug": "smart-tv", "organizationId": "org-1"}}})
		case strings.Contains(q, "deployableDevices"):
			devices := []map[string]any{
				{"id": "dev-1", "friendlyName": "bench-a", "deviceId": "000FFF9BB74C", "status": "ACTIVE"},
				{"id": "dev-2", "friendlyName": "bench-b", "deviceId": "000FFF000002", "status": "ACTIVE"},
			}
			for _, d := range devices {
				seen, ok := g.lastSeen[d["friendlyName"].(string)]
				if !ok {
					seen = time.Now().Add(-time.Minute)
				}
				d["lastSeenAt"] = seen.UTC().Format(time.RFC3339Nano)
			}
			reply(map[string]any{"deployableDevices": devices})
		case strings.Contains(q, "errorGroupByFingerprint"):
			g.vars = append(g.vars, req.Variables)
			fp, _ := req.Variables["fingerprint"].(string)
			if grp, ok := g.group[fp]; ok {
				reply(map[string]any{"errorGroupByFingerprint": grp})
			} else {
				reply(map[string]any{"errorGroupByFingerprint": nil})
			}
		case g.fail != "":
			_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]any{{"message": g.fail}}})
		case strings.Contains(q, "logs("):
			g.vars = append(g.vars, req.Variables)
			reply(map[string]any{"logs": map[string]any{"logs": g.logs, "hasMore": false, "totalCount": len(g.logs), "windowMinutes": 1440}})
		case strings.Contains(q, "log("):
			reply(map[string]any{"log": g.logByID[req.Variables["id"].(string)]})
		case strings.Contains(q, "errorOccurrence("):
			reply(map[string]any{"errorOccurrence": nil})
		default:
			t.Errorf("unexpected graph query: %s", q)
		}
	}
}

// telemetryEnv isolates config and auth, points the CLI at g, and returns an
// empty directory to run from (not a driver repo).
func telemetryEnv(t *testing.T, g *fakeGraph) string {
	t.Helper()
	return telemetryEnvWithHandler(t, g.handler(t))
}

func telemetryEnvWithHandler(t *testing.T, handler http.Handler) string {
	t.Helper()
	isolateConfig(t)
	t.Setenv("DRIVERFORGE_CREDENTIALS_BACKEND", "file")
	t.Setenv("DRIVERFORGE_AUTH_URL", "https://auth.example.test")
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("DRIVERFORGE_AGENT_MODE", "false")
	for _, k := range []string{envOrg, envProject, envDevice} {
		t.Setenv(k, "")
	}
	if err := auth.Save(auth.Credentials{AccessToken: "tok", Expiry: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	t.Setenv("DRIVERFORGE_GRAPH_URL", srv.URL)
	return t.TempDir()
}

// driverRepo makes a linked driver project and returns its root.
func driverRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for path, body := range map[string]string{
		"src/manifest.c4zproj":     "<Driver/>",
		".driverforge/config.json": `{"schema":1,"org":"acme","project":{"slug":"smart-tv","name":"Smart TV"}}`,
	} {
		p := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// run executes the CLI and returns stdout, stderr and the process exit status.
func run(t *testing.T, dir string, args ...string) (string, string, int) {
	t.Helper()
	root := newRootCmd()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs(append([]string{"--no-update-check", "--project-dir", dir}, args...))
	_, err := root.ExecuteC()
	if err == nil {
		return stdout.String(), stderr.String(), 0
	}
	return stdout.String(), stderr.String(), exitFor(err)
}

func logRow(id string, ms int64, msg, version string) map[string]any {
	return map[string]any{"id": id, "createdAt": ms, "level": "INFO", "message": msg,
		"traceId": "t-" + id, "driver": "smart_tv.c4z", "driverVersion": version, "controller": "000FFF9BB74C"}
}

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, s)
	}
	return m
}

// Inside a driver repo, the project comes from the repo and the device from
// the selection; --version narrows the read to one deploy.
func TestLogsInARepoReadsTheSelectedDeviceAndVersion(t *testing.T) {
	g := &fakeGraph{logs: []map[string]any{logRow("l2", 2000, "second", "12"), logRow("l1", 1000, "first", "12")}}
	telemetryEnv(t, g)
	repo := driverRepo(t)
	if err := orgctx.SetCurrent(orgctx.Org{ID: "org-1", Slug: "acme"}); err != nil {
		t.Fatal(err)
	}
	if err := orgctx.SetCurrentDevice(orgctx.Device{ID: "dev-1", Name: "bench-a", OrgID: "org-1", DeviceID: "000FFF9BB74C"}); err != nil {
		t.Fatal(err)
	}
	stdout, _, code := run(t, repo, "logs", "--version", "12", "-o", "json")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	out := decode(t, stdout)
	scope := out["scope"].(map[string]any)
	if scope["project"] != "smart-tv" || scope["version"] != "12" || scope["device"].(map[string]any)["name"] != "bench-a" {
		t.Errorf("scope = %v", scope)
	}
	entries := out["entries"].([]any)
	if len(entries) != 2 || entries[0].(map[string]any)["id"] != "l1" {
		t.Errorf("entries = %v, want l1 then l2 (oldest first)", entries)
	}
	filters := g.vars[0]["filters"].(map[string]any)
	if fmt.Sprint(filters["controllers"]) != "[000FFF9BB74C]" || fmt.Sprint(filters["driverVersions"]) != "[12]" {
		t.Errorf("server filters = %v, want the selected device and version", filters)
	}
}

// TestLogsCarryStructuredArgs: a log call's non-string arguments come back as
// its payload, nested, and render as JSON under the line in text output.
func TestLogsCarryStructuredArgs(t *testing.T) {
	withArgs := logRow("l2", 2000, "Response received: [table]", "12")
	withArgs["args"] = []any{"Response received:", map[string]any{"status": 200, "body": "OK"}}
	withArgs["argsTruncated"] = false
	g := &fakeGraph{logs: []map[string]any{withArgs, logRow("l1", 1000, "plain", "12")}}
	dir := telemetryEnv(t, g)
	scope := []string{"--org", "acme", "--project", "smart-tv", "--device", "bench-a"}

	stdout, _, code := run(t, dir, append([]string{"logs", "-o", "json"}, scope...)...)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	entries := decode(t, stdout)["entries"].([]any)
	if p := entries[0].(map[string]any)["payload"]; p != nil {
		t.Errorf("text-only log payload = %v, want null", p)
	}
	p, _ := entries[1].(map[string]any)["payload"].(map[string]any)
	if fmt.Sprint(p["args"]) != "[Response received: map[body:OK status:200]]" || p["argsTruncated"] != false {
		t.Errorf("payload = %v", p)
	}

	stdout, _, code = run(t, dir, append([]string{"logs", "-o", "text"}, scope...)...)
	if code != 0 {
		t.Fatalf("text: exit %d\n%s", code, stdout)
	}
	if !strings.Contains(stdout, "Response received: [table]\n    [\n      \"Response received:\",") || strings.Contains(stdout, "argsTruncated") {
		t.Errorf("text output:\n%s", stdout)
	}
}

func TestTextLogArgsCappedBySDK(t *testing.T) {
	e := telemetryread.FromLog(driverforgeapi.LogEntry{ID: "l1", Message: "m [table]",
		Args: json.RawMessage(`["m",{"items":[1,"[truncated]"]}]`), ArgsTruncated: true}, nil)
	var buf bytes.Buffer
	writeTextEntry(&buf, e)
	if !strings.Contains(buf.String(), "capped by the SDK") || strings.Contains(buf.String(), "argsTruncated") {
		t.Errorf("text:\n%s", buf.String())
	}
}

// TestReadsAskForMoreThanThirtyDays: with no --since, a read leaves the
// look-back to the server's clamp to the plan's retention, so an entry older
// than 30 days on a longer plan is still found.
func TestReadsAskForMoreThanThirtyDays(t *testing.T) {
	g := &fakeGraph{}
	dir := telemetryEnv(t, g)
	if _, _, code := run(t, dir, "logs", "--org", "acme", "--project", "smart-tv", "--device", "bench-a"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got, _ := g.vars[0]["timeRangeMinutes"].(float64); got <= 30*24*60 {
		t.Errorf("timeRangeMinutes = %v, want more than 30 days", got)
	}
}

func TestLogsFlagsAloneWorkOutsideARepo(t *testing.T) {
	g := &fakeGraph{logs: []map[string]any{logRow("l1", 1000, "first", "12")}}
	dir := telemetryEnv(t, g)
	stdout, _, code := run(t, dir, "logs", "--org", "acme", "--project", "smart-tv", "--device", "bench-b", "--version", "12")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, stdout)
	}
	if scope := decode(t, stdout)["scope"].(map[string]any); scope["device"].(map[string]any)["id"] != "000FFF000002" {
		t.Errorf("scope = %v, want bench-b", scope)
	}
}

// TestLogsFromASilentDeviceSayItIsNotReporting: an empty read from a
// controller that has stopped reporting says so, and a healthy one doesn't.
func TestLogsFromASilentDeviceSayItIsNotReporting(t *testing.T) {
	seen := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second)
	g := &fakeGraph{lastSeen: map[string]time.Time{"bench-b": seen}}
	dir := telemetryEnv(t, g)
	codes := func(device string) (map[string]any, []string) {
		stdout, _, code := run(t, dir, "logs", "--org", "acme", "--project", "smart-tv", "--device", device)
		if code != 0 {
			t.Fatalf("%s: exit %d\n%s", device, code, stdout)
		}
		var silent map[string]any
		var out []string
		for _, w := range decode(t, stdout)["warnings"].([]any) {
			w := w.(map[string]any)
			out = append(out, w["code"].(string))
			if w["code"] == warnDeviceSilent {
				silent = w
			}
		}
		return silent, out
	}

	silent, got := codes("bench-b")
	if silent == nil {
		t.Fatalf("bench-b warnings = %v, want %s", got, warnDeviceSilent)
	}
	if at := silent["details"].(map[string]any)["last_seen_at"]; at != seen.Format(time.RFC3339) {
		t.Errorf("last_seen_at = %v, want %s", at, seen.Format(time.RFC3339))
	}
	if !strings.Contains(silent["message"].(string), "bench-b") {
		t.Errorf("message = %q, want the device named", silent["message"])
	}

	if silent, got := codes("bench-a"); silent != nil || fmt.Sprint(got) != "[no_entries]" {
		t.Errorf("bench-a warnings = %v, want only no_entries", got)
	}
}

func TestSilenceWarningThreshold(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		lastSeen time.Time
		want     bool
	}{
		{time.Time{}, false}, // unknown is not silent
		{now.Add(-deviceSilenceThreshold + time.Second), false},
		{now.Add(-deviceSilenceThreshold), true},
	} {
		if got := silenceWarning(&scopeDevice{name: "x", lastSeen: tc.lastSeen}, now) != nil; got != tc.want {
			t.Errorf("last seen %s ago: silent = %v, want %v", now.Sub(tc.lastSeen), got, tc.want)
		}
	}
	if silenceWarning(nil, now) != nil {
		t.Error("no device: want no warning")
	}
}

// TestWaitTimeoutOnASilentDevice: a wait that times out on a silent
// controller carries when it was last seen, and doesn't advise waiting longer.
func TestWaitTimeoutOnASilentDevice(t *testing.T) {
	silent := silenceWarning(&scopeDevice{name: "bench-b", lastSeen: time.Now().Add(-time.Hour)}, time.Now())
	var buf bytes.Buffer
	_ = waitExit(false, true, silent, diagnostics{w: &buf, json: true})
	var line struct {
		Error struct {
			Code    string         `json:"code"`
			Hint    string         `json:"hint"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("%v: %s", err, buf.String())
	}
	e := line.Error
	if e.Code != "wait_timeout" || e.Details["device_not_reporting"] != true || e.Details["last_seen_at"] != silent.Details["last_seen_at"] {
		t.Errorf("error = %+v", e)
	}
	if strings.Contains(e.Hint, "--timeout") {
		t.Errorf("hint = %q, shouldn't suggest a longer wait", e.Hint)
	}
}

func TestLogsWithoutAProjectExits5WithoutPrompting(t *testing.T) {
	dir := telemetryEnv(t, &fakeGraph{})
	stdout, _, code := run(t, dir, "logs")
	if code != exitContext {
		t.Fatalf("exit %d, want %d", code, exitContext)
	}
	e := decode(t, stdout)["error"].(map[string]any)
	if e["code"] != codeContextUnresolved || !strings.Contains(e["hint"].(string), "--project") {
		t.Errorf("error = %v", e)
	}
}

func TestLogsWithSeveralDevicesAndNoneSelectedIsAmbiguous(t *testing.T) {
	dir := telemetryEnv(t, &fakeGraph{})
	stdout, _, code := run(t, dir, "logs", "--project", "smart-tv")
	if code != exitContext {
		t.Fatalf("exit %d, want %d", code, exitContext)
	}
	if e := decode(t, stdout)["error"].(map[string]any); e["code"] != codeContextAmbiguous {
		t.Errorf("error = %v", e)
	}
}

func TestEmptyVersionScopedReadWarnsNoEntries(t *testing.T) {
	dir := telemetryEnv(t, &fakeGraph{})
	stdout, _, code := run(t, dir, "logs", "--project", "smart-tv", "--device", "bench-a", "--version", "12")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	out := decode(t, stdout)
	warnings := out["warnings"].([]any)
	if out["count"].(float64) != 0 || len(warnings) != 1 || warnings[0].(map[string]any)["code"] != warnNoEntries {
		t.Errorf("out = %v", out)
	}
	if !strings.Contains(warnings[0].(map[string]any)["message"].(string), "--until-match") {
		t.Errorf("no_entries warning lacks the re-run hint: %v", warnings[0])
	}
}

func TestTruncatedPayloadNamesTheGetCommandThatFetchesItWhole(t *testing.T) {
	id := "6f1c2f9e-6c1a-4c39-9a51-0d4b8e1f2a3b"
	big := `{"data":"` + strings.Repeat("x", 200) + `"}`
	row := logRow(id, 1000, big, "12")
	g := &fakeGraph{logs: []map[string]any{row}, logByID: map[string]map[string]any{id: row}}
	dir := telemetryEnv(t, g)

	stdout, _, _ := run(t, dir, "logs", "--project", "smart-tv", "--device", "bench-a", "--max-payload-bytes", "50")
	out := decode(t, stdout)
	entry := out["entries"].([]any)[0].(map[string]any)
	if entry["truncated"] == nil || len(entry["message"].(string)) != 50 {
		t.Fatalf("entry = %v, want the message cut to 50 bytes and marked", entry)
	}
	w := out["warnings"].([]any)[0].(map[string]any)
	cmd := w["details"].(map[string]any)["entries"].([]any)[0].(map[string]any)["command"].(string)
	if w["code"] != warnPayloadTruncated || !strings.HasPrefix(cmd, "driverforge get "+id) {
		t.Fatalf("warning = %v", w)
	}

	args := strings.Fields(strings.TrimPrefix(cmd, "driverforge "))
	stdout, _, code := run(t, dir, append(args, "-o", "json")...)
	if code != 0 {
		t.Fatalf("get exit %d\n%s", code, stdout)
	}
	full := decode(t, stdout)["entry"].(map[string]any)
	if full["message"] != big || full["truncated"] != nil {
		t.Errorf("get returned %v, want the whole message", full)
	}
}

func TestOutputKeysStayWithinTheAllowList(t *testing.T) {
	g := &fakeGraph{logs: []map[string]any{logRow("l1", 1000, "first", "12")}}
	dir := telemetryEnv(t, g)
	stdout, _, _ := run(t, dir, "logs", "--project", "smart-tv", "--device", "bench-a")
	out := decode(t, stdout)
	envelopeKeys := []string{"scope", "entries", "count", "has_more", "next_cursor", "warnings", "wait"}
	for k := range out {
		if !slices.Contains(envelopeKeys, k) {
			t.Errorf("envelope key %q is outside the contract", k)
		}
	}
	for _, e := range out["entries"].([]any) {
		for k := range e.(map[string]any) {
			if !slices.Contains(telemetryread.AllowedKeys, k) {
				t.Errorf("entry key %q is outside the allow-list", k)
			}
		}
	}
}

func TestServerErrorsNeverReachTheOutput(t *testing.T) {
	internal := `Invalid prisma.telemetryLog.findMany() invocation on host db-primary.internal: relation "TelemetryLog" does not exist`
	dir := telemetryEnv(t, &fakeGraph{fail: internal})
	t.Setenv("DRIVERFORGE_AGENT_MODE", "true")
	stdout, stderr, code := run(t, dir, "logs", "--project", "smart-tv", "--device", "bench-a")
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	for _, s := range []string{stdout, stderr} {
		for _, leak := range []string{"prisma", "TelemetryLog", "db-primary", "graph api"} {
			if strings.Contains(s, leak) {
				t.Errorf("output leaks %q:\n%s", leak, s)
			}
		}
	}
	if e := decode(t, stdout)["error"].(map[string]any); e["code"] != codeInternal {
		t.Errorf("error = %v, want internal_error", e)
	}
}

func TestAgentModeStderrIsJSONLines(t *testing.T) {
	dir := telemetryEnv(t, &fakeGraph{})
	t.Setenv("DRIVERFORGE_AGENT_MODE", "true")
	// A usage error, a context error and a successful jsonl read all keep
	// stderr to JSON lines.
	for _, args := range [][]string{
		{"logs", "--tail", "0"},
		{"logs"},
		{"logs", "--project", "smart-tv", "--device", "bench-a", "-o", "jsonl"},
	} {
		_, stderr, _ := run(t, dir, args...)
		for _, line := range strings.Split(strings.TrimSpace(stderr), "\n") {
			if line == "" {
				continue
			}
			var v map[string]any
			if err := json.Unmarshal([]byte(line), &v); err != nil {
				t.Errorf("%v: stderr line isn't JSON: %q", args, line)
			}
		}
	}
}

func TestUsageErrorsExit2(t *testing.T) {
	dir := telemetryEnv(t, &fakeGraph{})
	for _, args := range [][]string{
		{"logs", "--tail", "0"},
		{"logs", "--grep", "("},
		{"logs", "--since", "yesterday"},
		{"logs", "--timeout", "11m", "--until-match", "x"},
		{"events", "--field", "level=warn"},
		{"errors", "-o", "yaml"},
		{"logs", "--bogus"},
	} {
		if _, _, code := run(t, dir, args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
}

func TestValidateDefaults(t *testing.T) {
	t.Setenv("DRIVERFORGE_AGENT_MODE", "false")
	now := time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
	o, err := readFlags{tail: 5000, untilMatch: "x"}.validate(telemetryread.KindLog, io.Discard, now)
	if err != nil {
		t.Fatal(err)
	}
	if o.tail != telemetryread.MaxPageSize || len(o.warnings) != 1 || o.warnings[0].Code != warnTailClamped {
		t.Errorf("tail %d warnings %v, want clamped to 1000 with a warning", o.tail, o.warnings)
	}
	if o.timeout != defaultWaitTimeout || o.format != formatJSON || o.window != maxLookbackMinutes {
		t.Errorf("timeout %s format %s window %d", o.timeout, o.format, o.window)
	}

	o, _ = readFlags{tail: 1, follow: true, since: "10m"}.validate(telemetryread.KindLog, io.Discard, now)
	if o.timeout != 0 || o.format != formatJSONL || o.window != 11 || !o.filter.Since.Equal(now.Add(-10*time.Minute)) {
		t.Errorf("follow: timeout %s format %s window %d since %s", o.timeout, o.format, o.window, o.filter.Since)
	}
}

// --version takes a number or latest; anything else is a usage error rather
// than a read that matches nothing.
func TestVersionMustBeANumberOrLatest(t *testing.T) {
	dir := telemetryEnv(t, &fakeGraph{})
	stdout, _, code := run(t, dir, "logs", "--project", "smart-tv", "--device", "bench-a", "--version", "current")
	if code != exitUsage {
		t.Fatalf("exit %d, want %d\n%s", code, exitUsage, stdout)
	}
	if e := decode(t, stdout)["error"].(map[string]any); e["code"] != codeUsage {
		t.Errorf("error = %v", e)
	}
}
