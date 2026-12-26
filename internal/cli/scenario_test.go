package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeapi"
	"github.com/driverforge/cli/internal/scenario"
	"github.com/driverforge/cli/internal/telemetryread"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

func writeScenario(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func runScenarioCmd(t *testing.T, args ...string) error {
	t.Helper()
	cmd := newScenarioRunCmd()
	cmd.SetArgs(args)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetContext(context.Background())
	return cmd.Execute()
}

func errCode(err error) string {
	var ue *clierr.UserError
	if !errors.As(err, &ue) {
		return ""
	}
	return ue.Code
}

func TestScenarioRunRejectsBadInputBeforeConnecting(t *testing.T) {
	dir := t.TempDir()
	old := flagProjectDir
	flagProjectDir = dir
	t.Cleanup(func() { flagProjectDir = old })

	good := writeScenario(t, dir, "good.yaml", "name: Good\nsteps: [{call: { function: ExecuteCommand, args: [A] }}]")
	bad := writeScenario(t, dir, "bad.yaml", "name: Bad\nsteps: [{wait: soon}]")
	needsVar := writeScenario(t, dir, "var.yaml", "name: Var\nsteps: [{call: { function: ExecuteCommand, args: ['${cmd}'] }}]")

	for _, tc := range []struct {
		name string
		args []string
		code string
	}{
		{"invalid file", []string{good, bad, "--driver", "x.c4z", "--driver-id", "4"}, codeScenarioInvalid},
		{"missing file", []string{filepath.Join(dir, "nope.yaml")}, codeScenarioInvalid},
		{"undefined var", []string{needsVar, "--driver", "x.c4z", "--driver-id", "4"}, codeScenarioInvalid},
		{"bad var flag", []string{good, "--var", "novalue"}, codeUsage},
		{"bad mock url", []string{good, "--mock", "tv=localhost:80"}, codeUsage},
		{"no driver", []string{good}, codeInputRequired},
		{"no scenarios", nil, codeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := runScenarioCmd(t, tc.args...)
			if got := errCode(err); got != tc.code {
				t.Fatalf("err = %v (code %q), want code %q", err, got, tc.code)
			}
		})
	}
}

func TestScenarioFilesListsYAMLInOrder(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"b.yaml", "a.yml", "notes.md"} {
		writeScenario(t, dir, n, "")
	}
	files, err := scenarioFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || filepath.Base(files[0]) != "a.yml" || filepath.Base(files[1]) != "b.yaml" {
		t.Fatalf("files = %v", files)
	}
}

func TestGraphTelemetryScopesReads(t *testing.T) {
	var bodies []string
	telemetryEnvWithHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case bytes.Contains(b, []byte("event(projectIds")):
			io.WriteString(w, `{"data":{"event":{"traceId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","name":"ExecuteCommand","status":"ok","startedAt":1765357200000,"driverVersion":"17","controller":"000FFF000001","args":[],"result":"done"}}}`)
		default:
			io.WriteString(w, `{"data":{"logs":{"logs":[],"hasMore":false,"windowMinutes":60}}}`)
		}
	}))
	g := &graphTelemetry{api: driverforgeapi.New(), projectID: "p1", controller: "000FFF000001"}
	e, err := g.Callback(context.Background(), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil || e == nil || *e.Status != "ok" || *e.DriverVersion != "17" {
		t.Fatalf("Callback = %+v, %v", e, err)
	}
	if _, err := g.Logs(context.Background(), scenario.Query{TraceID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Version: "17"}); err != nil {
		t.Fatal(err)
	}
	last := bodies[len(bodies)-1]
	for _, want := range []string{`"000FFF000001"`, `"17"`, `"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"`} {
		if !strings.Contains(last, want) {
			t.Errorf("log query lacks %s: %s", want, last)
		}
	}
}

func TestNewestVersion(t *testing.T) {
	v := func(s string) telemetryread.Entry { return telemetryread.Entry{DriverVersion: &s} }
	if got := newestVersion([]telemetryread.Entry{v("9"), v("12"), v("10")}); got != "12" {
		t.Fatalf("newest = %q", got)
	}
}

func TestRecordedCallsUseReplayDrafts(t *testing.T) {
	telemetryEnvWithHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case bytes.Contains(b, []byte("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")):
			io.WriteString(w, `{"errors":[{"message":"not found","extensions":{"code":"NOT_FOUND"}}]}`)
		default:
			io.WriteString(w, `{"data":{"eventReplayPreview":{"controller":"000FFF000001","deviceId":42,"defaults":{"kind":"call","name":"ReceivedFromProxy","args":[5001,"PLAY",{"ID":"s-1","N":3}]}}}}`)
		}
	}))
	status := "ok"
	events := []telemetryread.Entry{
		{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Status: &status},
		{ID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Status: &status},
	}
	calls, ids, skipped, err := recordedCalls(context.Background(), driverforgeapi.New(), "p1", nil, events)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || skipped != 1 || len(ids) != 1 || ids[0] != 42 {
		t.Fatalf("calls %+v ids %v skipped %d", calls, ids, skipped)
	}
	c := calls[0]
	got := fmt.Sprintf("%s %s %v %s", c.Kind, c.Name, c.Args, c.Status)
	if want := "call ReceivedFromProxy [5001 PLAY map[ID:s-1 N:3]] ok"; got != want {
		t.Errorf("call = %q, want %q", got, want)
	}
}

func TestRecordedPropertyChangesKeepTheirValues(t *testing.T) {
	telemetryEnvWithHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if bytes.Contains(b, []byte("cccccccccccccccccccccccccccccccc")) {
			io.WriteString(w, `{"data":{"eventReplayPreview":{"controller":"000FFF000001","deviceId":42,"defaults":{"kind":"property","name":"API Password"}}}}`)
			return
		}
		io.WriteString(w, `{"data":{"eventReplayPreview":{"controller":"000FFF000001","deviceId":42,"defaults":{"kind":"property","name":"Log Level","value":"Debug"}}}}`)
	}))
	status := "ok"
	events := []telemetryread.Entry{
		{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Status: &status,
			Payload: json.RawMessage(`{"args":["Log Level"],"result":null,"context":{"property":{"name":"Log Level","from":"Info","to":"Debug"}}}`)},
		{ID: "cccccccccccccccccccccccccccccccc", Status: &status,
			Payload: json.RawMessage(`{"args":["API Password"],"result":null,"context":{"property":{"name":"API Password","from":"[redacted]","to":"[redacted]"}}}`)},
	}
	calls, _, _, err := recordedCalls(context.Background(), driverforgeapi.New(), "p1", nil, events)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls %+v", calls)
	}
	if c := calls[0]; c.Value == nil || *c.Value != "Debug" || c.From == nil || *c.From != "Info" {
		t.Errorf("Log Level call = %+v", c)
	}
	if c := calls[1]; c.Value != nil || c.From != nil {
		t.Errorf("a redacted change kept a value: %+v", c)
	}
}

func TestRecordableEvents(t *testing.T) {
	event := func(name, payload string) telemetryread.Entry {
		return telemetryread.Entry{Name: &name, Payload: json.RawMessage(payload)}
	}
	for _, tc := range []struct {
		e    telemetryread.Entry
		want bool
	}{
		{event("ReceivedFromProxy", `{}`), true},
		{event("OnPropertyChanged", `{}`), true},
		// A driver's own function: only driverforge call records one.
		{event("Ping", `{"args":{"text":"hi"}}`), true},
		// Callbacks the recorded calls set off again by themselves.
		{event("OnTimerExpired", `{}`), false},
		{event("ReceivedFromNetwork", `{}`), false},
		{event("OnDriverLateInit", `{}`), false},
		{event("SetBindingAddress", `{"args":{"id":6001,"address":"10.0.0.5"}}`), true},
		// The SDK restoring a kept address after a restart.
		{event("SetBindingAddress", `{"args":{"id":6001,"address":"10.0.0.5"},"context":{"connection":{"from":"","to":"10.0.0.5","restored":true}}}`), false},
		{telemetryread.Entry{}, false},
	} {
		name := "<nil>"
		if tc.e.Name != nil {
			name = *tc.e.Name
		}
		if got := recordable(tc.e); got != tc.want {
			t.Errorf("recordable(%s %s) = %v, want %v", name, tc.e.Payload, got, tc.want)
		}
	}
}

func TestRecordedConnectionsAreNamedFromDriverXML(t *testing.T) {
	telemetryEnvWithHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a connection change asked Anvil for a replay draft")
	}))
	status, name := "ok", "SetBindingAddress"
	conns := []driverxml.NetworkConnection{{Binding: 6001, Name: "Device Control"}}
	events := []telemetryread.Entry{
		{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: &name, Status: &status,
			Payload: json.RawMessage(`{"args":{"id":6001,"address":"10.0.0.5"}}`)},
		{ID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Name: &name, Status: &status,
			Payload: json.RawMessage(`{"args":{"id":6099,"address":"10.0.0.6"}}`)},
	}
	calls, _, skipped, err := recordedCalls(context.Background(), driverforgeapi.New(), "p1", conns, events)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || skipped != 1 {
		t.Fatalf("calls %+v skipped %d", calls, skipped)
	}
	if c := calls[0]; c.Kind != "connection" || c.Name != "Device Control" || c.Value == nil || *c.Value != "10.0.0.5" {
		t.Errorf("connection call = %+v", c)
	}
	if _, _, skipped, _ := recordedCalls(context.Background(), driverforgeapi.New(), "p1", nil, events[:1]); skipped != 1 {
		t.Errorf("outside the driver's repo a connection change was recorded")
	}
}
