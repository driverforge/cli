package scenario

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/driverforge/cli/internal/agent"
	"github.com/driverforge/cli/internal/telemetryread"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

// clock is a fake clock that sleeping advances.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }
func (c *clock) Sleep(ctx context.Context, d time.Duration) error {
	c.now = c.now.Add(d)
	return ctx.Err()
}

// fakeDriver answers each invocation with a scripted event, which the fake
// telemetry reports after delay polls.
type fakeDriver struct {
	calls    []agent.DriverInvocation
	tel      *fakeTelemetry
	clock    *clock
	snapshot agent.DriverSnapshot
	// reply scripts the callback for each command name.
	reply map[string]reply
}

type reply struct {
	status string
	result string // JSON
	logs   []string
	delay  int // polls before the event is reported
}

func (d *fakeDriver) Invoke(_ context.Context, call agent.DriverInvocation) (string, error) {
	d.calls = append(d.calls, call)
	trace := fmt.Sprintf("%032x", len(d.calls))
	r, ok := d.reply[callKey(call)]
	if !ok {
		r = reply{status: "ok", result: "null"}
	}
	name := call.Name
	if call.Kind == agent.InvocationProperty {
		name = "OnPropertyChanged"
	}
	d.tel.add(event(trace, name, r.status, r.result, d.clock.now), r.delay)
	for _, l := range r.logs {
		d.tel.logs = append(d.tel.logs, logEntry(trace, l))
	}
	return trace, nil
}

// callKey names what a call does: its first text argument (the command, or
// the proxy message), otherwise the function, or the property set.
func callKey(call agent.DriverInvocation) string {
	for _, arg := range call.Args {
		if text, ok := arg.(string); ok {
			return text
		}
	}
	return call.Name
}

func (d *fakeDriver) Snapshot(context.Context) (agent.DriverSnapshot, error) {
	return d.snapshot, nil
}

type fakeTelemetry struct {
	mu      sync.Mutex
	events  []telemetryread.Entry
	pending map[string]int
	logs    []telemetryread.Entry
	queries []Query
}

func (f *fakeTelemetry) add(e telemetryread.Entry, delay int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending == nil {
		f.pending = map[string]int{}
	}
	f.events = append(f.events, e)
	f.pending[e.ID] = delay
}

func (f *fakeTelemetry) Callback(_ context.Context, trace string) (*telemetryread.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending[trace] > 0 {
		f.pending[trace]--
		return nil, nil
	}
	for _, e := range f.events {
		if e.ID == trace {
			return &e, nil
		}
	}
	return nil, nil
}

func (f *fakeTelemetry) Logs(_ context.Context, q Query) ([]telemetryread.Entry, error) {
	f.queries = append(f.queries, q)
	var out []telemetryread.Entry
	for _, l := range f.logs {
		if q.TraceID == "" || *l.CorrelationID == q.TraceID {
			out = append(out, l)
		}
	}
	return out, nil
}

func (f *fakeTelemetry) Errors(context.Context, Query) ([]telemetryread.Entry, error) {
	return nil, nil
}

func (f *fakeTelemetry) Events(_ context.Context, q Query) ([]telemetryread.Entry, error) {
	f.queries = append(f.queries, q)
	var out []telemetryread.Entry
	for _, e := range f.events {
		if at, _ := entryTime(e); !at.Before(q.Since) {
			out = append(out, e)
		}
	}
	return out, nil
}

func str(s string) *string { return &s }

func event(trace, name, status, result string, at time.Time) telemetryread.Entry {
	return telemetryread.Entry{
		ID: trace, Type: telemetryread.KindEvent, Name: str(name), Status: str(status),
		Timestamp:     at.UTC().Format(time.RFC3339Nano),
		Payload:       json.RawMessage(`{"args":[],"result":` + result + `}`),
		DriverVersion: str("17"), CorrelationID: str(trace),
	}
}

func logEntry(trace, msg string) telemetryread.Entry {
	return telemetryread.Entry{Type: telemetryread.KindLog, Message: str(msg), CorrelationID: str(trace)}
}

func newRun(t *testing.T, src string) (*Runner, *fakeDriver, *Scenario) {
	t.Helper()
	s, err := Parse("t.yaml", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{now: time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)}
	tel := &fakeTelemetry{}
	d := &fakeDriver{tel: tel, clock: c, reply: map[string]reply{}}
	return &Runner{Driver: d, Telemetry: tel, Now: c.Now, Sleep: c.Sleep}, d, s
}

func TestRunPassesAndReportsEachStep(t *testing.T) {
	r, d, s := newRun(t, `
name: Browse and play
vars: { station: s-1 }
steps:
  - call: { function: ReceivedFromProxy, args: [5001, BROWSE] }
    expect:
      result: { contains: "Favourites" }
      logs: [{ matches: "fetched \\d+ stations" }]
    capture: { first: 'id="([^"]+)"' }
  - wait: 90s
  - call: { function: ReceivedFromProxy, args: [5001, PLAY, { ID: "${first}", FROM: "${station}" }] }
  - set: { property: Volume, value: 30 }
  - expect:
      events: [{ name: OnPropertyChanged }]
      state:
        variables: { PLAY_STATE: Playing, MISSING: { exists: false } }
        properties: { Volume: 30 }
`)
	d.reply["BROWSE"] = reply{status: "ok", result: `"<item id=\"s-42\">Favourites</item>"`, logs: []string{"fetched 12 stations"}, delay: 2}
	d.snapshot = agent.DriverSnapshot{
		Properties: json.RawMessage(`{"Volume":"30"}`),
		Variables:  json.RawMessage(`{"1001":{"name":"PLAY_STATE","value":"Playing"}}`),
	}
	var reported []StepResult
	r.OnStep = func(sr StepResult) { reported = append(reported, sr) }

	res, err := r.Run(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Passed {
		t.Fatalf("failed: %+v", res.Steps)
	}
	if len(reported) != 5 || res.DriverVersion != "17" {
		t.Fatalf("reported %d steps, version %q", len(reported), res.DriverVersion)
	}
	if res.Steps[0].Captured["first"] != "s-42" || res.Steps[0].TraceID == "" {
		t.Errorf("browse step = %+v", res.Steps[0])
	}
	play := d.calls[1]
	wantPlay := agent.DriverInvocation{Kind: agent.InvocationCall, Name: "ReceivedFromProxy",
		Args: []any{5001, "PLAY", map[string]any{"ID": "s-42", "FROM": "s-1"}}}
	if !reflect.DeepEqual(play, wantPlay) {
		t.Errorf("play call = %+v", play)
	}
	if set := d.calls[2]; set.Kind != agent.InvocationProperty || set.Name != "Volume" || set.Value != "30" {
		t.Errorf("set call = %+v", set)
	}
	for _, q := range r.Telemetry.(*fakeTelemetry).queries {
		if q.Version != "17" {
			t.Errorf("telemetry read without the run's version: %+v", q)
		}
	}
}

func TestRunPointsAConnectionAtTheMock(t *testing.T) {
	r, d, s := newRun(t, `
name: Wire up
vars: { host: 192.168.1.50 }
steps:
  - name: point at the mock
    set: { connection: device control, address: "${host}" }
  - set: { connection: Discovery, address: "${host}" }
`)
	r.Connections = []driverxml.NetworkConnection{{Binding: 6001, Name: "Device Control",
		Ports: []driverxml.NetworkPort{{Number: 23, Type: "TCP", AutoConnect: true}}}}
	res, err := r.Run(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	want := agent.DriverInvocation{Kind: agent.InvocationConnection, Name: "Device Control", Binding: 6001, Address: "192.168.1.50",
		Ports: []agent.ConnectionPort{{Number: 23, Type: "TCP", Connect: true}}}
	if len(d.calls) != 1 || !reflect.DeepEqual(d.calls[0], want) {
		t.Fatalf("calls = %+v", d.calls)
	}
	if res.Passed || res.Steps[0].Status != StatusPassed || res.Steps[1].Status != StatusError ||
		!strings.Contains(res.Steps[1].Error, "Device Control (6001)") {
		t.Fatalf("steps = %+v", res.Steps)
	}
	if res.Steps[1].Name != `set connection Discovery to "192.168.1.50"` {
		t.Errorf("label = %q", res.Steps[1].Name)
	}
}

func TestRunFailsAStepAndSkipsTheRest(t *testing.T) {
	r, d, s := newRun(t, `
name: Fails
steps:
  - call: { function: ExecuteCommand, args: [BREAK] }
    expect: { within: 5s }
  - call: { function: ExecuteCommand, args: [NEXT] }
`)
	d.reply["BREAK"] = reply{status: "error", result: "null"}
	res, err := r.Run(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed || res.Steps[0].Status != StatusFailed || res.Steps[1].Status != StatusSkipped {
		t.Fatalf("steps = %+v", res.Steps)
	}
	c := res.Steps[0].Checks[0]
	if c.Check != "status" || c.Expected != "ok" || c.Actual != "error" {
		t.Errorf("status check = %+v", c)
	}
	if len(d.calls) != 1 {
		t.Errorf("sent %d calls after a failure", len(d.calls))
	}
}

func TestRunTimesOutWaitingForTheCallback(t *testing.T) {
	r, d, s := newRun(t, `
name: Silent
steps:
  - call: { function: ExecuteCommand, args: [SILENT] }
    expect: { within: 3s, result: 1 }
`)
	d.reply["SILENT"] = reply{status: "ok", result: "1", delay: 100}
	res, _ := r.Run(context.Background(), s)
	if res.Passed || len(res.Steps[0].Checks) != 2 || res.Steps[0].Checks[0].Message == "" {
		t.Fatalf("step = %+v", res.Steps[0])
	}
}

func TestRunExpectsAnErrorStatus(t *testing.T) {
	r, d, s := newRun(t, `
name: Rejects
steps:
  - call: { function: ExecuteCommand, args: [BAD] }
    expect: { status: error }
`)
	d.reply["BAD"] = reply{status: "error", result: "null"}
	if res, _ := r.Run(context.Background(), s); !res.Passed {
		t.Fatalf("steps = %+v", res.Steps)
	}
}

func TestRunFixedVersion(t *testing.T) {
	r, _, s := newRun(t, `
name: Fixed
steps:
  - call: { function: ExecuteCommand, args: [A] }
    expect: { logs: [x], within: 1s }
`)
	r.Version = "12"
	res, _ := r.Run(context.Background(), s)
	if res.DriverVersion != "12" {
		t.Fatalf("version = %q", res.DriverVersion)
	}
}

// mockServer is a device mock following the control convention.
type mockServer struct {
	mu       sync.Mutex
	state    map[string]any
	requests []map[string]any
	faults   map[string]bool
	clock    time.Duration
	calls    []string
}

func (m *mockServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	var in map[string]any
	_ = json.Unmarshal(body, &in)
	m.calls = append(m.calls, r.Method+" "+r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "POST /_mock/reset":
		m.state, m.requests, m.faults = map[string]any{"power": "off"}, nil, map[string]bool{}
		w.WriteHeader(http.StatusNoContent)
	case "GET /_mock/state":
		var faults []string
		for f, on := range m.faults {
			if on {
				faults = append(faults, f)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"state": m.state, "requests": m.requests, "faults": faults})
	case "POST /_mock/state":
		for k, v := range in {
			m.state[k] = v
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"state": m.state, "requests": m.requests})
	case "POST /_mock/advance":
		m.clock += time.Duration(in["seconds"].(float64)) * time.Second
		_ = json.NewEncoder(w).Encode(map[string]any{"time": "later"})
	case "POST /_mock/faults":
		if in["name"] != "auth_expired" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "no fault named " + fmt.Sprint(in["name"])})
			return
		}
		m.faults[in["name"].(string)] = in["enabled"].(bool)
		_ = json.NewEncoder(w).Encode(map[string]any{"faults": []string{}})
	default:
		// The device API: record the request, as the convention requires.
		var decoded any
		_ = json.Unmarshal(body, &decoded)
		m.requests = append(m.requests, map[string]any{"method": r.Method, "path": r.URL.Path, "body": decoded})
		if r.URL.Path == "/v1/power" {
			m.state["power"] = decoded.(map[string]any)["on"]
		}
	}
}

// deviceDriver is a fake driver whose commands call the mock's device API,
// as a real driver would call the device.
type deviceDriver struct {
	*fakeDriver
	api string
}

func (d *deviceDriver) Invoke(ctx context.Context, call agent.DriverInvocation) (string, error) {
	if key := callKey(call); key == "ON" || key == "OFF" {
		body := fmt.Sprintf(`{"on": %v}`, key == "ON")
		resp, err := http.Post(d.api+"/v1/power", "application/json", strings.NewReader(body))
		if err != nil {
			return "", err
		}
		resp.Body.Close()
	}
	return d.fakeDriver.Invoke(ctx, call)
}

func TestRunDrivesAndChecksTheMock(t *testing.T) {
	srv := &mockServer{state: map[string]any{}, faults: map[string]bool{}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	r, d, s := newRun(t, `
name: Power
steps:
  - mock: { reset: true, state: { input: hdmi1 }, faults: { auth_expired: false }, advance: 10m }
  - call: { function: ExecuteCommand, args: ["ON"] }
    expect:
      mock:
        state: { power: true, input: hdmi1 }
        received:
          - { method: POST, path: /v1/power, body: { on: true }, count: 1 }
  - call: { function: ExecuteCommand, args: ["OFF"] }
    expect:
      mock:
        received:
          - { path: /v1/power, count: 1 }
          - { path: /v1/power, body: { on: true }, count: 0 }
`)
	m, err := NewHTTPMock(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	r.Driver = &deviceDriver{fakeDriver: d, api: ts.URL}
	r.Mocks = map[string]Mock{"tv": m}
	res, err := r.Run(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Passed {
		t.Fatalf("steps = %+v", res.Steps)
	}
	if srv.clock != 10*time.Minute {
		t.Errorf("advanced the mock by %v", srv.clock)
	}
	var writes []string
	for _, c := range srv.calls {
		if strings.HasPrefix(c, "POST /_mock/") {
			writes = append(writes, c)
		}
	}
	want := "[POST /_mock/reset POST /_mock/state POST /_mock/faults POST /_mock/advance]"
	if fmt.Sprint(writes) != want {
		t.Fatalf("control calls = %v, want %s", writes, want)
	}
}

func TestRunReportsMockFailures(t *testing.T) {
	srv := &mockServer{state: map[string]any{}, faults: map[string]bool{}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	m, _ := NewHTTPMock(ts.URL)

	r, _, s := newRun(t, "name: x\nsteps: [{mock: {faults: {typo: true}}}]")
	r.Mocks = map[string]Mock{"tv": m}
	res, _ := r.Run(context.Background(), s)
	if res.Steps[0].Status != StatusError || !strings.Contains(res.Steps[0].Error, "no fault named typo") {
		t.Fatalf("step = %+v", res.Steps[0])
	}

	r, _, s = newRun(t, "name: x\nsteps: [{mock: {reset: true}}]")
	r.Mocks = map[string]Mock{"tv": m, "cloud": m}
	res, _ = r.Run(context.Background(), s)
	if !strings.Contains(res.Steps[0].Error, "name one with target") {
		t.Fatalf("step = %+v", res.Steps[0])
	}

	r, _, s = newRun(t, "name: x\nsteps: [{mock: {reset: true}}]")
	res, _ = r.Run(context.Background(), s)
	if !strings.Contains(res.Steps[0].Error, "no mock is configured") {
		t.Fatalf("step = %+v", res.Steps[0])
	}

	r, d, s := newRun(t, `
name: x
steps:
  - call: { function: ExecuteCommand, args: ["ON"] }
    expect: { within: 2s, mock: { received: [{ path: /v1/volume }] } }
`)
	r.Driver = &deviceDriver{fakeDriver: d, api: ts.URL}
	r.Mocks = map[string]Mock{"tv": m}
	res, _ = r.Run(context.Background(), s)
	c := res.Steps[0].Checks[len(res.Steps[0].Checks)-1]
	if res.Passed || c.Check != "mock.received[0]" || c.Actual == nil {
		t.Fatalf("check = %+v", c)
	}
	if _, err := json.Marshal(res); err != nil {
		t.Fatalf("result doesn't encode: %v", err)
	}
}

func TestNewHTTPMockRejectsNonHTTP(t *testing.T) {
	for _, u := range []string{"", "tcp://x:1", "localhost:8080", "http://"} {
		if _, err := NewHTTPMock(u); err == nil {
			t.Errorf("accepted %q", u)
		}
	}
}
