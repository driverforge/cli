package scenario

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/driverforge/cli/internal/telemetryread"
)

// matchEntries checks each matcher against log or error messages: each must
// match at least one.
func matchEntries(what string, matchers []Matcher, entries []telemetryread.Entry) []Check {
	messages := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Message != nil {
			messages = append(messages, *e.Message)
		}
	}
	var checks []Check
	for i, m := range matchers {
		c := Check{Check: fmt.Sprintf("%s[%d]", what, i)}
		for _, msg := range messages {
			if ok, _ := m.Match(msg); ok {
				c.Passed = true
				break
			}
		}
		if !c.Passed {
			c.Message = fmt.Sprintf("no matching %s among %d", singular(what), len(messages))
			c.Expected, c.Actual = m, sample(messages)
		}
		checks = append(checks, c)
	}
	return checks
}

func singular(what string) string {
	if what == "logs" {
		return "log line"
	}
	return "error"
}

// sample keeps a failure's evidence readable: the newest few values.
func sample[T any](values []T) []T {
	const keep = 10
	if len(values) > keep {
		return values[len(values)-keep:]
	}
	return values
}

func matchEvents(expects []EventExpect, entries []telemetryread.Entry) []Check {
	var checks []Check
	for i, want := range expects {
		c := Check{Check: fmt.Sprintf("events[%d]", i)}
		var seen []string
		for _, e := range entries {
			name := ""
			if e.Name != nil {
				name = *e.Name
			}
			if name != want.Name {
				continue
			}
			seen = append(seen, name)
			if want.Status != "" && (e.Status == nil || *e.Status != want.Status) {
				continue
			}
			if ok, _ := want.Args.Match(callbackArgs(e)); !ok {
				continue
			}
			if ok, _ := want.Result.Match(callbackResult(e)); !ok {
				continue
			}
			c.Passed = true
			break
		}
		if !c.Passed {
			if len(seen) == 0 {
				c.Message = fmt.Sprintf("no %s call was reported", want.Name)
			} else {
				c.Message = fmt.Sprintf("%d %s calls were reported; none matched", len(seen), want.Name)
			}
			c.Expected = want
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				if e.Name != nil {
					names = append(names, *e.Name)
				}
			}
			c.Actual = sample(names)
		}
		checks = append(checks, c)
	}
	return checks
}

// variableValues maps a driver's variables by name to their values.
// DriverWorks lists them by variable ID, each with its name and value.
func variableValues(raw json.RawMessage) map[string]any {
	out := map[string]any{}
	var byID map[string]map[string]any
	if json.Unmarshal(raw, &byID) != nil {
		var list []map[string]any
		if json.Unmarshal(raw, &list) != nil {
			return out
		}
		byID = map[string]map[string]any{}
		for i, v := range list {
			byID[strconv.Itoa(i)] = v
		}
	}
	for _, v := range byID {
		name, _ := first(v, "name", "NAME").(string)
		if name == "" {
			continue
		}
		out[name] = first(v, "value", "VALUE")
	}
	return out
}

func first(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	return nil
}

func propertyValues(raw json.RawMessage) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

// MarshalJSON reports an event matcher as the scenario wrote it.
func (ev EventExpect) MarshalJSON() ([]byte, error) {
	out := map[string]any{"name": ev.Name}
	if ev.Status != "" {
		out["status"] = ev.Status
	}
	if ev.Args.Set {
		out["args"] = jsonable(ev.Args.Value)
	}
	if ev.Result.Set {
		out["result"] = jsonable(ev.Result.Value)
	}
	return json.Marshal(out)
}
