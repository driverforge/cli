package scenario

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/driverforge/cli/internal/agent"
)

// Validate checks a decoded step. A value still holding a ${placeholder} is
// checked once it has been substituted.
func (s *Step) Validate() error {
	if err := s.validateShape(); err != nil {
		return err
	}
	if err := s.validateCapture(); err != nil {
		return err
	}
	for _, check := range []func() error{s.validateCall, s.validateSet, s.validateWait, s.validateMock} {
		if err := check(); err != nil {
			return err
		}
	}
	if s.Expect != nil {
		if err := s.Expect.validate(s.Call != nil || s.Set != nil); err != nil {
			return fmt.Errorf("expect: %w", err)
		}
	}
	return nil
}

// validateShape checks the step does exactly one thing.
func (s *Step) validateShape() error {
	actions := 0
	for _, set := range []bool{s.Call != nil, s.Set != nil, s.Wait != "", s.Mock != nil} {
		if set {
			actions++
		}
	}
	switch {
	case actions > 1:
		return errors.New("a step does one thing: call, set, wait, mock or expect")
	case actions == 0 && s.Expect == nil:
		return errors.New("a step needs one of call, set, wait, mock or expect")
	case s.Expect != nil && s.Wait != "":
		return errors.New("a wait can't have expectations; add an expect step after it")
	}
	return nil
}

func (s *Step) validateCapture() error {
	if len(s.Capture) > 0 && s.Call == nil && s.Set == nil {
		return errors.New("capture reads a callback's result, so it goes on a call or set")
	}
	for name, pattern := range s.Capture {
		if !varName.MatchString(name) {
			return fmt.Errorf("capture: %q isn't a valid variable name", name)
		}
		if !resolved(pattern) {
			continue
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("capture %s: %v", name, err)
		}
	}
	return nil
}

func (s *Step) validateCall() error {
	if s.Call == nil {
		return nil
	}
	f := s.Call.Function
	if strings.TrimSpace(f) == "" {
		return errors.New("call: function is required")
	}
	if resolved(f) && !agent.IsFunctionName(f) {
		return fmt.Errorf("call: function must be a driver function or Control4 callback such as ExecuteCommand, not %q (Lua's built-in functions can't be called)", f)
	}
	if slices.Contains(s.Call.Args, nil) {
		return errors.New("call: an argument can't be null; a call can't pass nil")
	}
	return nil
}

func (s *Step) validateSet() error {
	if s.Set == nil {
		return nil
	}
	property, connection := strings.TrimSpace(s.Set.Property) != "", strings.TrimSpace(s.Set.Connection) != ""
	switch {
	case property == connection:
		return errors.New("set: give either property (with value) or connection (with address)")
	case property && s.Set.Address != "":
		return errors.New("set: a property takes value, not address")
	case connection && s.Set.Value != "":
		return errors.New("set: a connection takes address, not value")
	case connection && strings.TrimSpace(s.Set.Address) == "":
		return errors.New("set: connection needs an address")
	}
	return nil
}

func (s *Step) validateWait() error {
	if s.Wait == "" {
		return nil
	}
	return checkDuration("wait", s.Wait)
}

func (s *Step) validateMock() error {
	m := s.Mock
	if m == nil {
		return nil
	}
	if !m.Reset && len(m.State) == 0 && m.Advance == "" && len(m.Faults) == 0 {
		return errors.New("mock: give at least one of reset, state, advance or faults")
	}
	if m.Advance == "" {
		return nil
	}
	return checkDuration("mock advance", m.Advance)
}

func (e *Expect) validate(callback bool) error {
	if e.Within != "" {
		if err := checkDuration("within", e.Within); err != nil {
			return err
		}
	}
	if !callback && (e.Status != "" || e.Result.Set) {
		return errors.New("status and result check a call or set's own callback; on an expect step, use events")
	}
	if err := checkStatus(e.Status); err != nil {
		return err
	}
	if err := e.Result.Validate(); err != nil {
		return fmt.Errorf("result: %w", err)
	}
	if err := validateList("logs", e.Logs); err != nil {
		return err
	}
	if err := validateList("errors", e.Errors); err != nil {
		return err
	}
	for _, check := range []func() error{e.validateEvents, e.validateState, e.validateMock} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func validateList(what string, matchers []Matcher) error {
	for i, m := range matchers {
		if err := m.Validate(); err != nil {
			return fmt.Errorf("%s[%d]: %w", what, i, err)
		}
	}
	return nil
}

// validateNamed checks a set of named matchers, naming the bad one.
func validateNamed(prefix string, matchers map[string]Matcher) error {
	for name, m := range matchers {
		if err := m.Validate(); err != nil {
			return fmt.Errorf("%s%s: %w", prefix, name, err)
		}
	}
	return nil
}

func (e *Expect) validateEvents() error {
	for i, ev := range e.Events {
		if strings.TrimSpace(ev.Name) == "" {
			return fmt.Errorf("events[%d]: name is required", i)
		}
		if err := checkStatus(ev.Status); err != nil {
			return fmt.Errorf("events[%d]: %w", i, err)
		}
		prefix := fmt.Sprintf("events[%d].", i)
		if err := validateNamed(prefix, map[string]Matcher{"args": ev.Args, "result": ev.Result}); err != nil {
			return err
		}
	}
	return nil
}

func (e *Expect) validateState() error {
	if e.State == nil {
		return nil
	}
	if err := validateNamed("state.variables.", e.State.Variables); err != nil {
		return err
	}
	return validateNamed("state.properties.", e.State.Properties)
}

func (e *Expect) validateMock() error {
	m := e.Mock
	if m == nil {
		return nil
	}
	if err := m.State.Validate(); err != nil {
		return fmt.Errorf("mock.state: %w", err)
	}
	for i, r := range m.Received {
		if err := validateNamed(fmt.Sprintf("mock.received[%d].", i), r.matchers()); err != nil {
			return err
		}
		if r.Count != nil && *r.Count < 0 {
			return fmt.Errorf("mock.received[%d].count can't be negative", i)
		}
	}
	return nil
}

func (r RequestExpect) matchers() map[string]Matcher {
	return map[string]Matcher{
		"method": r.Method, "path": r.Path, "query": r.Query,
		"headers": r.Headers, "body": r.Body, "message": r.Message,
	}
}

func checkStatus(s string) error {
	switch s {
	case "", "ok", "error":
		return nil
	}
	return fmt.Errorf("status is ok or error, not %q", s)
}

func checkDuration(what, v string) error {
	if !resolved(v) {
		return nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return fmt.Errorf("%s: %q isn't a duration such as 500ms, 90s or 5m", what, v)
	}
	return nil
}
