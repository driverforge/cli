package scenario

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/driverforge/cli/internal/telemetryread"
)

// verify retries the step's expectations until they all hold or the step's
// within passes, returning the last outcome of each. An error is a step that
// couldn't be checked at all, such as telemetry that can't be read.
func (st *run) verify(ctx context.Context, step *Step, exp *Expect, ss *stepState) ([]Check, error) {
	deadline := ss.sent.Add(exp.within())
	for {
		checks, err := st.evaluate(ctx, step, exp, ss)
		if err != nil {
			return checks, err
		}
		done := true
		for _, c := range checks {
			done = done && c.Passed
		}
		if done || !st.Now().Before(deadline) {
			return checks, nil
		}
		if err := st.Sleep(ctx, st.PollEvery); err != nil {
			return checks, err
		}
	}
}

func (st *run) evaluate(ctx context.Context, step *Step, exp *Expect, ss *stepState) ([]Check, error) {
	var checks []Check
	callback := ss.traceID != ""
	if callback && ss.callback == nil {
		e, err := st.Telemetry.Callback(ctx, ss.traceID)
		if err != nil {
			return nil, err
		}
		if e != nil {
			ss.callback = e
			if st.Version == "" && e.DriverVersion != nil {
				st.Version = *e.DriverVersion
			}
			if at, ok := entryTime(*e); ok {
				ss.since, st.anchor = at, at
			}
		}
	}
	if callback {
		checks = append(checks, st.callbackChecks(exp, ss)...)
	}

	q := Query{Since: ss.since, Version: st.Version}
	if callback {
		if ss.callback == nil && (len(exp.Logs) > 0 || len(exp.Errors) > 0 || len(exp.Events) > 0) {
			// Without its event, neither the version nor the start time
			// the other reads need is known yet.
			checks = append(checks, Check{Check: "telemetry", Message: "waiting for the callback to be reported"})
			return checks, nil
		}
		q = Query{TraceID: ss.traceID, Version: st.Version}
	}
	if len(exp.Logs) > 0 {
		entries, err := st.Telemetry.Logs(ctx, q)
		if err != nil {
			return nil, err
		}
		checks = append(checks, matchEntries("logs", exp.Logs, entries)...)
	}
	if len(exp.Errors) > 0 {
		entries, err := st.Telemetry.Errors(ctx, q)
		if err != nil {
			return nil, err
		}
		checks = append(checks, matchEntries("errors", exp.Errors, entries)...)
	}
	if len(exp.Events) > 0 {
		entries, err := st.Telemetry.Events(ctx, Query{Since: ss.since, Version: st.Version})
		if err != nil {
			return nil, err
		}
		entries = slices.DeleteFunc(entries, func(e telemetryread.Entry) bool { return ss.traceID != "" && e.ID == ss.traceID })
		checks = append(checks, matchEvents(exp.Events, entries)...)
	}
	if exp.State != nil {
		c, err := st.stateChecks(ctx, exp.State)
		if err != nil {
			return nil, err
		}
		checks = append(checks, c...)
	}
	if exp.Mock != nil {
		c, err := st.mockChecks(ctx, exp.Mock)
		if err != nil {
			return nil, err
		}
		checks = append(checks, c...)
	}
	return checks, nil
}

func (st *run) callbackChecks(exp *Expect, ss *stepState) []Check {
	want := exp.Status
	if want == "" {
		want = "ok"
	}
	if ss.callback == nil {
		c := []Check{{Check: "status", Message: "the callback hasn't been reported", Expected: want}}
		if exp.Result.Set {
			c = append(c, Check{Check: "result", Message: "the callback hasn't been reported", Expected: exp.Result})
		}
		return c
	}
	got := ""
	if ss.callback.Status != nil {
		got = *ss.callback.Status
	}
	checks := []Check{{Check: "status", Passed: got == want}}
	if got != want {
		checks[0].Message = fmt.Sprintf("the callback ended %s", orNone(got))
		checks[0].Expected, checks[0].Actual = want, got
	}
	if exp.Result.Set {
		result := callbackResult(*ss.callback)
		ok, why := exp.Result.Match(result)
		c := Check{Check: "result", Passed: ok}
		if !ok {
			c.Message, c.Expected, c.Actual = why, exp.Result, result
		}
		checks = append(checks, c)
	}
	return checks
}

func orNone(s string) string {
	if s == "" {
		return "without a status"
	}
	return s
}

// callbackResult is the handler's return value from its event's payload.
func callbackResult(e telemetryread.Entry) any {
	var p struct {
		Result json.RawMessage `json:"result"`
	}
	_ = json.Unmarshal(e.Payload, &p)
	return decodeJSON(p.Result)
}

func callbackArgs(e telemetryread.Entry) any {
	var p struct {
		Args json.RawMessage `json:"args"`
	}
	_ = json.Unmarshal(e.Payload, &p)
	return decodeJSON(p.Args)
}

func entryTime(e telemetryread.Entry) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, e.Timestamp)
	return t, err == nil
}

func (st *run) stateChecks(ctx context.Context, want *StateExpect) ([]Check, error) {
	if st.Driver == nil {
		return nil, errors.New("no driver to read state from")
	}
	snap, err := st.Driver.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	groups := []struct {
		name   string
		want   map[string]Matcher
		values map[string]any
	}{
		{"variables", want.Variables, variableValues(snap.Variables)},
		{"properties", want.Properties, propertyValues(snap.Properties)},
	}
	var checks []Check
	for _, g := range groups {
		names := make([]string, 0, len(g.want))
		for n := range g.want {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			m := g.want[n]
			actual, ok := g.values[n]
			if !ok {
				actual = missing
			}
			pass, why := m.Match(actual)
			c := Check{Check: "state." + g.name + "." + n, Passed: pass}
			if !pass {
				c.Message, c.Expected = why, m
				if ok {
					c.Actual = actual
				}
			}
			checks = append(checks, c)
		}
	}
	return checks, nil
}

// capture takes each variable's value from the callback's result: the first
// group of the pattern's first match, or the whole match without a group.
func (st *run) capture(patterns map[string]string, callback *telemetryread.Entry) (map[string]string, *Check) {
	if callback == nil {
		return nil, &Check{Check: "capture", Message: "the callback hasn't been reported, so there's no result to capture from"}
	}
	result := text(callbackResult(*callback))
	out := map[string]string{}
	names := make([]string, 0, len(patterns))
	for n := range patterns {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		re := regexp.MustCompile(patterns[name])
		m := re.FindStringSubmatch(result)
		if m == nil {
			return nil, &Check{Check: "capture." + name, Message: "the pattern didn't match the result", Expected: patterns[name], Actual: result}
		}
		if len(m) > 1 {
			out[name] = m[1]
		} else {
			out[name] = m[0]
		}
	}
	return out, nil
}
