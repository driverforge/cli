package scenario

import (
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestParseValidScenario(t *testing.T) {
	s, err := Parse("ok.yaml", []byte(`
name: Pause and resume
vars: { episode: e-1 }
steps:
  - mock: { reset: true }
  - name: Play
    call: { function: ReceivedFromProxy, args: [5001, PLAY, { ID: "${episode}", N: 3 }] }
    expect:
      result: { contains: ok }
      logs: [{ matches: "streaming" }]
      within: 10s
    capture: { stream: 'url=(\S+)' }
  - wait: 90s
  - set: { property: Poll Interval, value: 30 }
  - call: { function: ExecuteCommand, args: [SEEK, { URL: "${stream}" }] }
  - expect:
      events: [{ name: OnTimerExpired }]
      mock: { received: [{ path: /v1/position, body: { seconds: { between: [85, 95] } } }] }
`))
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "Pause and resume" || len(s.Steps) != 6 {
		t.Fatalf("parsed %q with %d steps", s.Name, len(s.Steps))
	}
	step, err := s.Steps[1].Resolve(map[string]string{"episode": "e-7"})
	if err != nil {
		t.Fatal(err)
	}
	want := &Call{Function: "ReceivedFromProxy", Args: []any{5001, "PLAY", map[string]any{"ID": "e-7", "N": 3}}}
	if !reflect.DeepEqual(step.Call, want) {
		t.Errorf("call = %+v, want %+v", step.Call, want)
	}
	if step.Label() != "Play" || step.Action() != ActionCall {
		t.Errorf("label %q action %q", step.Label(), step.Action())
	}
}

func TestParseRejectsInvalidScenarios(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"no name":          {"steps: [{wait: 1s}]", "name is required"},
		"no steps":         {"name: x", "steps is required"},
		"unknown key":      {"name: x\nsteps: [{wait: 1s}]\ntimeout: 3", "timeout"},
		"unknown step":     {"name: x\nsteps: [{sned: {command: A}}]", "sned"},
		"two actions":      {"name: x\nsteps: [{wait: 1s, call: { function: ExecuteCommand, args: [A] }}]", "one thing"},
		"empty step":       {"name: x\nsteps: [{name: nothing}]", "needs one of"},
		"bad duration":     {"name: x\nsteps: [{wait: soon}]", "isn't a duration"},
		"wrong type":       {"name: x\nsteps: [{call: { function: ExecuteCommand, args: {a: 1} }}]", "cannot unmarshal"},
		"bad function":     {"name: x\nsteps: [{call: { function: Driver.Run }}]", "driver function or Control4 callback"},
		"builtin function": {"name: x\nsteps: [{call: { function: print }}]", "built-in functions"},
		"null argument":    {"name: x\nsteps: [{call: { function: ExecuteCommand, args: [A, null] }}]", "can't be null"},
		"no function":      {"name: x\nsteps: [{call: { args: [A] }}]", "function is required"},
		"undefined var":    {"name: x\nsteps: [{call: { function: ExecuteCommand, args: ['${nope}'] }}]", "${nope}"},
		"var before capt":  {"name: x\nsteps:\n- call: { function: ExecuteCommand, args: ['${id}'] }\n- call: { function: ExecuteCommand, args: [A] }\n  capture: {id: x}", "${id}"},
		"bad regex":        {"name: x\nsteps: [{call: { function: ExecuteCommand, args: [A] }, expect: {result: {matches: '('}}}]", "matches"},
		"mixed matcher":    {"name: x\nsteps: [{call: { function: ExecuteCommand, args: [A] }, expect: {result: {contains: a, id: 1}}}]", "mixes operators"},
		"bad between":      {"name: x\nsteps: [{call: { function: ExecuteCommand, args: [A] }, expect: {result: {between: [9, 1]}}}]", "between"},
		"status on wait":   {"name: x\nsteps: [{expect: {status: ok}}]", "use events"},
		"bad status":       {"name: x\nsteps: [{call: { function: ExecuteCommand, args: [A] }, expect: {status: fine}}]", "ok or error"},
		"expect on wait":   {"name: x\nsteps: [{wait: 1s, expect: {logs: [a]}}]", "can't have expectations"},
		"capture on mock":  {"name: x\nsteps: [{mock: {reset: true}, capture: {a: b}}]", "capture"},
		"empty mock":       {"name: x\nsteps: [{mock: {target: tv}}]", "at least one"},
		"bad var name":     {"name: x\nvars: {'a-b': 1}\nsteps: [{wait: 1s}]", "variable name"},
		"set nothing":      {"name: x\nsteps: [{set: {value: 1}}]", "either property"},
		"set both":         {"name: x\nsteps: [{set: {property: A, connection: B, address: c}}]", "either property"},
		"property addr":    {"name: x\nsteps: [{set: {property: A, address: c}}]", "takes value"},
		"connection val":   {"name: x\nsteps: [{set: {connection: B, value: c}}]", "takes address"},
		"no address":       {"name: x\nsteps: [{set: {connection: B}}]", "needs an address"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse("bad.yaml", []byte(tc.yaml))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "scenario.") {
				t.Errorf("error names a Go type: %v", err)
			}
			if !strings.HasPrefix(err.Error(), "bad.yaml") {
				t.Errorf("error doesn't name the file: %v", err)
			}
		})
	}
}

func TestCheckAcceptsVarOverrides(t *testing.T) {
	s, err := Parse("x.yaml", []byte("name: x\nvars: {a: 1}\nsteps: [{wait: 1s}]"))
	if err != nil {
		t.Fatal(err)
	}
	s.Steps = append(s.Steps, mustRaw(t, "call: { function: ExecuteCommand, args: ['${b}'] }"))
	if err := s.Check("x.yaml", nil); err == nil {
		t.Fatal("accepted an undefined variable")
	}
	if err := s.Check("x.yaml", map[string]string{"b": "2"}); err != nil {
		t.Fatal(err)
	}
}

func TestSubstitution(t *testing.T) {
	raw := mustRaw(t, `
call: { function: ExecuteCommand, args: ["PLAY_${kind}", { ID: "${id}", RAW: "$${id}" }] }
expect: { result: { between: ["${lo}", 95] } }
wait: ""
`)
	step, err := raw.Resolve(map[string]string{"kind": "EPISODE", "id": "e 7", "lo": "85"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []any{"PLAY_EPISODE", map[string]any{"ID": "e 7", "RAW": "${id}"}}; !reflect.DeepEqual(step.Call.Args, want) {
		t.Errorf("args = %+v, want %+v", step.Call.Args, want)
	}
	if ok, why := step.Expect.Result.Match(90); !ok {
		t.Errorf("between with a substituted bound: %s", why)
	}
	if _, err := raw.Resolve(map[string]string{}); err == nil {
		t.Error("resolved without values")
	}
}

func mustRaw(t *testing.T, src string) RawStep {
	t.Helper()
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(src), &n); err != nil {
		t.Fatal(err)
	}
	return RawStep{node: *n.Content[0]}
}

func TestMockHostVariable(t *testing.T) {
	s, err := Parse("m.yaml", []byte(`
name: Wire up
steps:
  - set: { property: IP Address, value: "${mock.tv.host}" }
`))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.MockHosts(); len(got) != 1 || got[0] != "tv" {
		t.Errorf("mock hosts = %v", got)
	}
	if err := s.Check("m.yaml", map[string]string{}); err == nil || !strings.Contains(err.Error(), "${mock.tv.host}") {
		t.Errorf("checked without the mock's host: %v", err)
	}
	vars := map[string]string{"mock.tv.host": "192.168.1.50"}
	if err := s.Check("m.yaml", vars); err != nil {
		t.Fatal(err)
	}
	step, err := s.Steps[0].Resolve(vars)
	if err != nil {
		t.Fatal(err)
	}
	if step.Set.Value != "192.168.1.50" {
		t.Errorf("value = %q", step.Set.Value)
	}
}
