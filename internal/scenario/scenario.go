// Package scenario reads, runs and records driver scenarios: scripts of calls,
// waits, device-mock actions and expectations run against a driver on a
// development controller. docs/scenarios.md is the file format's reference;
// docs/device-mocks.md is the mock control convention the mock steps use.
package scenario

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Scenario is a parsed scenario file. Steps stay as YAML until they run, so
// variables are substituted into each step with the values it runs with.
type Scenario struct {
	Name        string
	Description string
	Vars        map[string]string
	Steps       []RawStep
}

// RawStep is one step as written, before variables are substituted.
type RawStep struct {
	node yaml.Node
	line int
}

// Step is one step with its variables substituted.
type Step struct {
	Name    string            `yaml:"name,omitempty"`
	Call    *Call             `yaml:"call,omitempty"`
	Set     *Set              `yaml:"set,omitempty"`
	Wait    string            `yaml:"wait,omitempty"`
	Mock    *MockAction       `yaml:"mock,omitempty"`
	Expect  *Expect           `yaml:"expect,omitempty"`
	Capture map[string]string `yaml:"capture,omitempty"`
}

// Call runs a driver function with its arguments, in order: a Control4
// callback such as ExecuteCommand or ReceivedFromProxy, or any global
// function the driver defines.
type Call struct {
	Function string `yaml:"function"`
	Args     []any  `yaml:"args,omitempty"`
}

// Set changes a property and calls OnPropertyChanged, or points a network
// connection driver.xml declares at a new address and reconnects it.
type Set struct {
	Property   string `yaml:"property,omitempty"`
	Value      string `yaml:"value,omitempty"`
	Connection string `yaml:"connection,omitempty"`
	Address    string `yaml:"address,omitempty"`
}

// MockAction drives a device mock through its control endpoints.
type MockAction struct {
	Target  string          `yaml:"target,omitempty"`
	Reset   bool            `yaml:"reset,omitempty"`
	State   map[string]any  `yaml:"state,omitempty"`
	Advance string          `yaml:"advance,omitempty"`
	Faults  map[string]bool `yaml:"faults,omitempty"`
}

// Expect is what must hold after a step, or on its own as a step.
type Expect struct {
	Status string        `yaml:"status,omitempty"`
	Result Matcher       `yaml:"result,omitempty"`
	Logs   []Matcher     `yaml:"logs,omitempty"`
	Errors []Matcher     `yaml:"errors,omitempty"`
	Events []EventExpect `yaml:"events,omitempty"`
	State  *StateExpect  `yaml:"state,omitempty"`
	Mock   *MockExpect   `yaml:"mock,omitempty"`
	Within string        `yaml:"within,omitempty"`
}

// EventExpect matches another handler call seen in telemetry.
type EventExpect struct {
	Name   string  `yaml:"name"`
	Args   Matcher `yaml:"args,omitempty"`
	Result Matcher `yaml:"result,omitempty"`
	Status string  `yaml:"status,omitempty"`
}

// StateExpect matches the running driver's variables and properties by name.
type StateExpect struct {
	Variables  map[string]Matcher `yaml:"variables,omitempty"`
	Properties map[string]Matcher `yaml:"properties,omitempty"`
}

// MockExpect matches a device mock's state and the requests it received.
type MockExpect struct {
	Target   string          `yaml:"target,omitempty"`
	State    Matcher         `yaml:"state,omitempty"`
	Received []RequestExpect `yaml:"received,omitempty"`
}

// RequestExpect matches requests a mock received.
type RequestExpect struct {
	Method  Matcher `yaml:"method,omitempty"`
	Path    Matcher `yaml:"path,omitempty"`
	Query   Matcher `yaml:"query,omitempty"`
	Headers Matcher `yaml:"headers,omitempty"`
	Body    Matcher `yaml:"body,omitempty"`
	Message Matcher `yaml:"message,omitempty"`
	Count   *int    `yaml:"count,omitempty"`
}

// Action names, as results report them.
const (
	ActionCall   = "call"
	ActionSet    = "set"
	ActionWait   = "wait"
	ActionMock   = "mock"
	ActionExpect = "expect"
)

// DefaultWithin is how long expectations are retried when a step doesn't say.
const DefaultWithin = 30 * time.Second

// Action is the step's action.
func (s *Step) Action() string {
	switch {
	case s.Call != nil:
		return ActionCall
	case s.Set != nil:
		return ActionSet
	case s.Wait != "":
		return ActionWait
	case s.Mock != nil:
		return ActionMock
	}
	return ActionExpect
}

// Label is the step's name, or a description of what it does.
func (s *Step) Label() string {
	if s.Name != "" {
		return s.Name
	}
	switch s.Action() {
	case ActionCall:
		return callLabel(s.Call)
	case ActionSet:
		if s.Set.Connection != "" {
			return fmt.Sprintf("set connection %s to %q", s.Set.Connection, s.Set.Address)
		}
		return fmt.Sprintf("set %s to %q", s.Set.Property, s.Set.Value)
	case ActionWait:
		return "wait " + s.Wait
	case ActionMock:
		var parts []string
		if s.Mock.Reset {
			parts = append(parts, "reset")
		}
		if len(s.Mock.State) > 0 {
			parts = append(parts, "set state")
		}
		if len(s.Mock.Faults) > 0 {
			parts = append(parts, "faults")
		}
		if s.Mock.Advance != "" {
			parts = append(parts, "advance "+s.Mock.Advance)
		}
		label := "mock " + strings.Join(parts, ", ")
		if s.Mock.Target != "" {
			label += " (" + s.Mock.Target + ")"
		}
		return label
	}
	return "expect"
}

// within is how long the step's expectations are retried.
func (e *Expect) within() time.Duration {
	if e == nil || e.Within == "" {
		return DefaultWithin
	}
	d, err := time.ParseDuration(e.Within)
	if err != nil {
		return DefaultWithin
	}
	return d
}

// InvalidError is a scenario file that can't be run, with where in it.
type InvalidError struct {
	File string
	Line int
	Msg  string
}

func (e *InvalidError) Error() string {
	loc := e.File
	if e.Line > 0 {
		loc += ":" + strconv.Itoa(e.Line)
	}
	if loc == "" {
		return e.Msg
	}
	return loc + ": " + e.Msg
}

// Parse reads and validates a scenario. name is the file, for messages.
func Parse(name string, data []byte) (*Scenario, error) {
	var doc struct {
		Name        string            `yaml:"name"`
		Description string            `yaml:"description"`
		Vars        map[string]string `yaml:"vars"`
		Steps       []yaml.Node       `yaml:"steps"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, &InvalidError{File: name, Msg: "the file is empty"}
		}
		return nil, &InvalidError{File: name, Msg: yamlMessage(err)}
	}
	s := &Scenario{Name: strings.TrimSpace(doc.Name), Description: doc.Description, Vars: doc.Vars}
	if s.Name == "" {
		return nil, &InvalidError{File: name, Msg: "name is required"}
	}
	if len(doc.Steps) == 0 {
		return nil, &InvalidError{File: name, Msg: "steps is required and can't be empty"}
	}
	for v := range s.Vars {
		if !varName.MatchString(v) {
			return nil, &InvalidError{File: name, Msg: fmt.Sprintf("vars: %q isn't a valid variable name (letters, digits and _)", v)}
		}
	}
	for _, n := range doc.Steps {
		s.Steps = append(s.Steps, RawStep{node: n, line: n.Line})
	}
	return s, s.check(name, nil, false)
}

// Check validates every step and that each variable has a value before it's
// used. overrides are the --var values.
func (s *Scenario) Check(file string, overrides map[string]string) error {
	return s.check(file, overrides, true)
}

// check is Check. Parsing has no values from the CLI yet, so it leaves the
// ${mock.<name>.host} variables the CLI defines to the run's own check.
func (s *Scenario) check(file string, overrides map[string]string, withMockHosts bool) error {
	known := map[string]bool{}
	for k := range s.Vars {
		known[k] = true
	}
	for k := range overrides {
		known[k] = true
	}
	for i, raw := range s.Steps {
		for _, ref := range refs(&raw.node) {
			if !known[ref] && (withMockHosts || !IsMockHost(ref)) {
				return &InvalidError{File: file, Line: raw.line, Msg: fmt.Sprintf("step %d uses ${%s}, which has no value: add it to vars, pass --var %s=…, or capture it in an earlier step", i+1, ref, ref)}
			}
		}
		// Placeholders decode as text, so a step validates before its
		// variables have values; Validate skips what they'd fill in.
		step, err := decodeStep(&raw.node)
		if err == nil {
			err = step.Validate()
		}
		if err != nil {
			return &InvalidError{File: file, Line: raw.line, Msg: fmt.Sprintf("step %d: %v", i+1, err)}
		}
		for k := range step.Capture {
			known[k] = true
		}
	}
	return nil
}

// Resolve substitutes vars into the raw step and decodes it.
func (r RawStep) Resolve(vars map[string]string) (*Step, error) {
	n := cloneNode(&r.node)
	if err := substitute(n, vars); err != nil {
		return nil, err
	}
	step, err := decodeStep(n)
	if err != nil {
		return nil, err
	}
	return step, step.Validate()
}

// Line is the step's line in its file.
func (r RawStep) Line() int { return r.line }

func decodeStep(n *yaml.Node) (*Step, error) {
	// Node.Decode can't reject unknown keys, so go through the encoder.
	data, err := yaml.Marshal(n)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var s Step
	if err := dec.Decode(&s); err != nil {
		return nil, errors.New(yamlMessage(err))
	}
	return &s, nil
}

// yamlMessage drops the decoder's prefix and the line numbers of the
// re-encoded step, which don't match the file.
func yamlMessage(err error) string {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	msg = strings.TrimPrefix(msg, "unmarshal errors:\n")
	msg = lineRef.ReplaceAllString(msg, "")
	msg = unknownField.ReplaceAllString(msg, "unknown key $1")
	msg = goType.ReplaceAllString(msg, "")
	return strings.TrimSpace(msg)
}

var (
	lineRef      = regexp.MustCompile(`line \d+: `)
	unknownField = regexp.MustCompile(`field (\S+) not found in type \S+`)
	goType       = regexp.MustCompile(` into (\[\])?(map\[\w+\])?\*?(scenario\.)?\w+`)
)

// callLabel describes a call by its function and its leading text
// arguments, which name what it does: "call ExecuteCommand START".
func callLabel(c *Call) string {
	label := "call " + c.Function
	for _, arg := range c.Args {
		text, ok := arg.(string)
		if !ok {
			break
		}
		label += " " + text
	}
	return label
}
