package scenario

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

// snapshotBaselines records how many requests each mock has received, so a
// later received check only sees requests that came after.
func (st *run) snapshotBaselines(ctx context.Context) error {
	if !st.usesMock {
		return nil
	}
	for name, m := range st.Mocks {
		s, err := m.State(ctx)
		if err != nil {
			return fmt.Errorf("reading mock %s: %w", name, err)
		}
		st.baselines[name] = len(s.Requests)
	}
	return nil
}

func (st *run) mock(target string) (string, Mock, error) {
	if target == "" {
		if len(st.Mocks) == 1 {
			for name, m := range st.Mocks {
				return name, m, nil
			}
		}
		if len(st.Mocks) == 0 {
			return "", nil, errors.New("no mock is configured: add one to mocks in .driverforge/test.json, or pass --mock name=url")
		}
		return "", nil, fmt.Errorf("more than one mock is configured (%s): name one with target", mockNames(st.Mocks))
	}
	m, ok := st.Mocks[target]
	if !ok {
		return "", nil, fmt.Errorf("no mock named %q is configured (have: %s)", target, mockNames(st.Mocks))
	}
	return target, m, nil
}

func mockNames(mocks map[string]Mock) string {
	names := make([]string, 0, len(mocks))
	for n := range mocks {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return "none"
	}
	return fmt.Sprint(names)
}

func (st *run) mockAction(ctx context.Context, a *MockAction) error {
	name, m, err := st.mock(a.Target)
	if err != nil {
		return err
	}
	if a.Reset {
		if err := m.Reset(ctx); err != nil {
			return err
		}
		st.baselines[name] = 0
	}
	if len(a.State) > 0 {
		if err := m.SetState(ctx, a.State); err != nil {
			return err
		}
	}
	faults := make([]string, 0, len(a.Faults))
	for f := range a.Faults {
		faults = append(faults, f)
	}
	sort.Strings(faults)
	for _, f := range faults {
		if err := m.Fault(ctx, f, a.Faults[f]); err != nil {
			return err
		}
	}
	if a.Advance != "" {
		d, _ := time.ParseDuration(a.Advance)
		if err := m.Advance(ctx, d); err != nil {
			return err
		}
	}
	return nil
}

func (st *run) mockChecks(ctx context.Context, want *MockExpect) ([]Check, error) {
	name, m, err := st.mock(want.Target)
	if err != nil {
		return nil, err
	}
	s, err := m.State(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading mock %s: %w", name, err)
	}
	var checks []Check
	if want.State.Set {
		pass, why := want.State.Match(s.State)
		c := Check{Check: "mock.state", Passed: pass}
		if !pass {
			c.Message, c.Expected, c.Actual = why, want.State, s.State
		}
		checks = append(checks, c)
	}
	if len(want.Received) == 0 {
		return checks, nil
	}
	reqs := s.Requests
	if base := st.baselines[name]; base <= len(reqs) {
		reqs = reqs[base:]
	}
	for i, rw := range want.Received {
		n := 0
		for _, req := range reqs {
			if rw.match(req) {
				n++
			}
		}
		c := Check{Check: fmt.Sprintf("mock.received[%d]", i)}
		switch {
		case rw.Count != nil:
			c.Passed = n == *rw.Count
			if !c.Passed {
				c.Message = fmt.Sprintf("%d requests matched, expected %d", n, *rw.Count)
			}
		default:
			c.Passed = n > 0
			if !c.Passed {
				c.Message = fmt.Sprintf("no request matched among %d received", len(reqs))
			}
		}
		if !c.Passed {
			c.Expected, c.Actual = rw, sample(reqs)
		}
		checks = append(checks, c)
	}
	return checks, nil
}

func (rw RequestExpect) match(req map[string]any) bool {
	for key, m := range rw.matchers() {
		if !m.Set {
			continue
		}
		v, ok := req[key]
		if !ok {
			v = missing
		}
		if pass, _ := m.Match(v); !pass {
			return false
		}
	}
	return true
}

// MarshalJSON reports a request matcher as the scenario wrote it.
func (rw RequestExpect) MarshalJSON() ([]byte, error) {
	out := map[string]any{}
	for k, m := range rw.matchers() {
		if m.Set {
			out[k] = jsonable(m.Value)
		}
	}
	if rw.Count != nil {
		out["count"] = *rw.Count
	}
	return json.Marshal(out)
}
