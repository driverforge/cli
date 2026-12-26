package scenario

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/driverforge/cli/internal/agent"
	"github.com/driverforge/cli/internal/telemetryread"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

// Driver is the driver under test on the controller.
type Driver interface {
	Invoke(ctx context.Context, call agent.DriverInvocation) (traceID string, err error)
	Snapshot(ctx context.Context) (agent.DriverSnapshot, error)
}

// Telemetry reads what the driver reported. Reads other than Callback are
// scoped to the run's controller, driver and Query.Version.
type Telemetry interface {
	// Callback is the event for one handler call, or nil until it arrives.
	Callback(ctx context.Context, traceID string) (*telemetryread.Entry, error)
	Logs(ctx context.Context, q Query) ([]telemetryread.Entry, error)
	Errors(ctx context.Context, q Query) ([]telemetryread.Entry, error)
	Events(ctx context.Context, q Query) ([]telemetryread.Entry, error)
}

// Query selects telemetry: one callback's trace, or everything from Since.
type Query struct {
	TraceID string
	Since   time.Time
	Version string
}

// Step statuses.
const (
	StatusPassed  = "passed"
	StatusFailed  = "failed"
	StatusError   = "error"
	StatusSkipped = "skipped"
)

// Result is one scenario run.
type Result struct {
	Name          string       `json:"name"`
	Passed        bool         `json:"passed"`
	ElapsedMS     int64        `json:"elapsed_ms"`
	DriverVersion string       `json:"-"`
	Steps         []StepResult `json:"steps"`
}

// StepResult is one step's outcome.
type StepResult struct {
	Index     int               `json:"index"`
	Name      string            `json:"name"`
	Action    string            `json:"action"`
	Status    string            `json:"status"`
	ElapsedMS int64             `json:"elapsed_ms"`
	TraceID   string            `json:"trace_id,omitempty"`
	Checks    []Check           `json:"checks,omitempty"`
	Captured  map[string]string `json:"captured,omitempty"`
	Error     string            `json:"error,omitempty"`
}

// Check is one expectation's outcome. Expected and Actual are set when it
// failed.
type Check struct {
	Check    string `json:"check"`
	Passed   bool   `json:"passed"`
	Message  string `json:"message,omitempty"`
	Expected any    `json:"expected,omitempty"`
	Actual   any    `json:"actual,omitempty"`
}

// Runner runs scenarios.
type Runner struct {
	Driver    Driver
	Telemetry Telemetry
	Mocks     map[string]Mock
	Vars      map[string]string // --var overrides
	// Connections are the network connections driver.xml declares, which a
	// set step can name.
	Connections []driverxml.NetworkConnection
	Version     string // the driver version to read; "" learns it from the first callback

	// OnStep, when set, is called as each step finishes.
	OnStep func(StepResult)

	PollEvery time.Duration // default 1s
	Now       func() time.Time
	Sleep     func(ctx context.Context, d time.Duration) error
}

// run is one scenario's state.
type run struct {
	*Runner
	vars map[string]string
	// The last send or set: where an expect step's telemetry reads start,
	// and the request counts its mock checks start after.
	anchor    time.Time
	baselines map[string]int
	usesMock  bool
}

// Run runs the scenario. A step that fails stops it; the rest are skipped.
// The error is only for a cancelled ctx.
func (r *Runner) Run(ctx context.Context, s *Scenario) (Result, error) {
	r.defaults()
	st := &run{Runner: r, vars: map[string]string{}, baselines: map[string]int{}}
	for k, v := range s.Vars {
		st.vars[k] = v
	}
	for k, v := range r.Vars {
		st.vars[k] = v
	}
	st.usesMock = len(r.Mocks) > 0
	st.anchor = r.Now()

	started := r.Now()
	res := Result{Name: s.Name, Passed: true}
	for i, raw := range s.Steps {
		if !res.Passed {
			sr := StepResult{Index: i + 1, Status: StatusSkipped}
			if step, err := raw.Resolve(st.vars); err == nil {
				sr.Name, sr.Action = step.Label(), step.Action()
			}
			res.Steps = append(res.Steps, sr)
			r.report(sr)
			continue
		}
		sr := st.step(ctx, i+1, raw)
		if ctx.Err() != nil {
			res.Passed = false
			res.Steps = append(res.Steps, sr)
			res.ElapsedMS = r.Now().Sub(started).Milliseconds()
			res.DriverVersion = r.Version
			return res, ctx.Err()
		}
		res.Steps = append(res.Steps, sr)
		r.report(sr)
		if sr.Status != StatusPassed {
			res.Passed = false
		}
	}
	res.ElapsedMS = r.Now().Sub(started).Milliseconds()
	res.DriverVersion = r.Version
	return res, nil
}

func (r *Runner) defaults() {
	if r.PollEvery == 0 {
		r.PollEvery = time.Second
	}
	if r.Now == nil {
		r.Now = time.Now
	}
	if r.Sleep == nil {
		r.Sleep = sleep
	}
}

func (r *Runner) report(sr StepResult) {
	if r.OnStep != nil {
		r.OnStep(sr)
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// stepState is what a step's checks read: its callback, once it arrives.
type stepState struct {
	traceID  string
	callback *telemetryread.Entry
	since    time.Time // where reads of telemetry after the step begin
	sent     time.Time // local time the step's action ran
}

func (st *run) step(ctx context.Context, index int, raw RawStep) (sr StepResult) {
	began := st.Now()
	sr = StepResult{Index: index, Action: ActionExpect}
	defer func() { sr.ElapsedMS = st.Now().Sub(began).Milliseconds() }()

	step, err := raw.Resolve(st.vars)
	if err != nil {
		sr.Status, sr.Error = StatusError, err.Error()
		return sr
	}
	sr.Name, sr.Action = step.Label(), step.Action()
	fail := func(err error) StepResult {
		sr.Status, sr.Error = StatusError, err.Error()
		return sr
	}

	ss := &stepState{since: st.anchor, sent: began}
	if step.Action() == ActionCall || step.Action() == ActionSet {
		if err := st.snapshotBaselines(ctx); err != nil {
			return fail(err)
		}
		if st.Driver == nil {
			return fail(errors.New("no driver to send to"))
		}
		call, err := st.invocation(step)
		if err != nil {
			return fail(err)
		}
		trace, err := st.Driver.Invoke(ctx, call)
		if err != nil {
			return fail(err)
		}
		ss.traceID, sr.TraceID = trace, trace
		ss.sent = st.Now()
		// Until the callback arrives, reads start at the local send time.
		st.anchor, ss.since = ss.sent, ss.sent
	}

	switch step.Action() {
	case ActionWait:
		d, _ := time.ParseDuration(step.Wait)
		if err := st.Sleep(ctx, d); err != nil {
			return fail(err)
		}
		sr.Status = StatusPassed
		return sr
	case ActionMock:
		if err := st.snapshotBaselines(ctx); err != nil {
			return fail(err)
		}
		if err := st.mockAction(ctx, step.Mock); err != nil {
			return fail(err)
		}
	}

	exp := step.Expect
	if exp == nil {
		exp = &Expect{}
	}
	checks, err := st.verify(ctx, step, exp, ss)
	sr.Checks = checks
	if err != nil {
		return fail(err)
	}
	for _, c := range checks {
		if !c.Passed {
			sr.Status = StatusFailed
			return sr
		}
	}
	if len(step.Capture) > 0 {
		captured, check := st.capture(step.Capture, ss.callback)
		if check != nil {
			sr.Checks = append(sr.Checks, *check)
			sr.Status = StatusFailed
			return sr
		}
		sr.Captured = captured
		for k, v := range captured {
			st.vars[k] = v
		}
	}
	sr.Status = StatusPassed
	return sr
}

func (st *run) invocation(step *Step) (agent.DriverInvocation, error) {
	if c := step.Call; c != nil {
		return agent.DriverInvocation{Kind: agent.InvocationCall, Name: c.Function, Args: c.Args}, nil
	}
	if name := step.Set.Connection; name != "" {
		conn, ok := driverxml.FindNetworkConnection(st.Connections, name)
		if !ok {
			return agent.DriverInvocation{}, unknownConnection(name, st.Connections)
		}
		return agent.ConnectionChange(conn, step.Set.Address), nil
	}
	return agent.DriverInvocation{Kind: agent.InvocationProperty, Name: step.Set.Property, Value: step.Set.Value}, nil
}

// unknownConnection is the failure for a set step naming a connection
// driver.xml doesn't declare as a network connection.
func unknownConnection(name string, conns []driverxml.NetworkConnection) error {
	if len(conns) == 0 {
		return fmt.Errorf("set: driver.xml declares no network connection, so there's no %q to set", name)
	}
	return fmt.Errorf("set: driver.xml has no network connection %q; it has %s",
		name, strings.Join(driverxml.NetworkConnectionNames(conns), ", "))
}
