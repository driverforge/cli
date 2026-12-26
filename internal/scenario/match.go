package scenario

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Matcher is an expected value as a scenario writes it: a scalar compared as
// text, an operator object ({contains: …}, {matches: …}, {between: […]},
// {equals: …}, {exists: …}) or an object of keys to matchers. Set reports
// whether the scenario gave one at all.
type Matcher struct {
	Value any
	Set   bool
}

// UnmarshalYAML records that the key was present, even with a null value.
func (m *Matcher) UnmarshalYAML(n *yaml.Node) error {
	m.Set = true
	return n.Decode(&m.Value)
}

// MarshalJSON reports the matcher as the scenario wrote it.
func (m Matcher) MarshalJSON() ([]byte, error) { return json.Marshal(jsonable(m.Value)) }

// MarshalYAML writes the matcher back as written.
func (m Matcher) MarshalYAML() (any, error) { return m.Value, nil }

// Exact is a matcher for v as an equality check.
func Exact(v any) Matcher { return Matcher{Value: v, Set: true} }

var operators = []string{"equals", "contains", "matches", "between", "exists"}

// missing stands for a key that isn't there, which only {exists: false}
// accepts.
type missingValue struct{}

var missing = missingValue{}

// Validate reports a matcher that can never be evaluated: an unknown or
// mixed operator, a regex that doesn't compile, a malformed range.
func (m Matcher) Validate() error {
	if !m.Set {
		return nil
	}
	return validateValue(m.Value)
}

func validateValue(v any) error {
	obj, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	ops, keys := 0, 0
	for k := range obj {
		if slices.Contains(operators, k) {
			ops++
		} else {
			keys++
		}
	}
	if ops > 0 && keys > 0 {
		return fmt.Errorf("mixes operators (%s) with keys to match; put a literal object under equals", strings.Join(operators, ", "))
	}
	if ops == 0 {
		for k, sub := range obj {
			if err := validateValue(sub); err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
		}
		return nil
	}
	if re, ok := obj["matches"]; ok {
		s, isText := re.(string)
		if !isText {
			return fmt.Errorf("matches takes a regular expression")
		}
		if _, err := regexp.Compile(s); err != nil {
			return fmt.Errorf("matches: %v", err)
		}
	}
	if c, ok := obj["contains"]; ok {
		if _, isText := c.(string); !isText {
			return fmt.Errorf("contains takes text")
		}
	}
	if b, ok := obj["between"]; ok {
		if _, _, err := bounds(b); err != nil {
			return err
		}
	}
	if e, ok := obj["exists"]; ok {
		if _, isBool := e.(bool); !isBool {
			return fmt.Errorf("exists takes true or false")
		}
	}
	return nil
}

func bounds(v any) (lo, hi float64, err error) {
	list, ok := v.([]any)
	if ok && len(list) == 2 {
		var okLo, okHi bool
		lo, okLo = number(list[0])
		hi, okHi = number(list[1])
		if okLo && okHi && lo <= hi {
			return lo, hi, nil
		}
	}
	return 0, 0, fmt.Errorf("between takes two numbers, lowest first, such as [85, 95]")
}

// Match reports whether actual satisfies the matcher, and why not when it
// doesn't. actual is decoded JSON (or YAML): maps, slices, strings, numbers,
// bools and nil.
func (m Matcher) Match(actual any) (bool, string) {
	if !m.Set {
		return true, ""
	}
	return matchValue(m.Value, actual)
}

func matchValue(expected, actual any) (bool, string) {
	obj, ok := expected.(map[string]any)
	if !ok {
		if actual == missing {
			return false, "not present"
		}
		if list, isList := expected.([]any); isList {
			return equalJSON(list, actual)
		}
		if text(expected) == text(actual) && actual != nil || expected == nil && actual == nil {
			return true, ""
		}
		return false, fmt.Sprintf("expected %s, got %s", quote(expected), quote(actual))
	}
	if isOperator(obj) {
		return matchOperators(obj, actual)
	}
	return matchObject(obj, actual)
}

func isOperator(obj map[string]any) bool {
	for k := range obj {
		if slices.Contains(operators, k) {
			return true
		}
	}
	return false
}

func matchOperators(obj map[string]any, actual any) (bool, string) {
	if e, ok := obj["exists"].(bool); ok {
		if e == (actual == missing) {
			if e {
				return false, "not present"
			}
			return false, fmt.Sprintf("expected no value, got %s", quote(actual))
		}
	}
	if actual == missing {
		if len(obj) == 1 && obj["exists"] == false {
			return true, ""
		}
		return false, "not present"
	}
	if want, ok := obj["equals"]; ok {
		if pass, why := equalJSON(want, actual); !pass {
			return false, why
		}
	}
	if want, ok := obj["contains"].(string); ok && !strings.Contains(text(actual), want) {
		return false, fmt.Sprintf("expected to contain %q, got %s", want, quote(actual))
	}
	if pattern, ok := obj["matches"].(string); ok {
		re, err := regexp.Compile(pattern)
		if err != nil || !re.MatchString(text(actual)) {
			return false, fmt.Sprintf("expected to match /%s/, got %s", pattern, quote(actual))
		}
	}
	if b, ok := obj["between"]; ok {
		lo, hi, err := bounds(b)
		n, isNum := number(actual)
		if err != nil || !isNum || n < lo || n > hi {
			return false, fmt.Sprintf("expected a number from %s to %s, got %s", text(lo), text(hi), quote(actual))
		}
	}
	return true, ""
}

func matchObject(obj map[string]any, actual any) (bool, string) {
	if s, ok := actual.(string); ok {
		// A handler's result is often an object serialised as text.
		var decoded any
		if json.Unmarshal([]byte(s), &decoded) == nil {
			actual = decoded
		}
	}
	if _, ok := actual.(map[string]any); !ok {
		return false, fmt.Sprintf("expected an object, got %s", quote(actual))
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if pass, why := matchValue(obj[k], lookup(actual, k)); !pass {
			return false, k + ": " + why
		}
	}
	return true, ""
}

// lookup follows a key, or a dotted path of keys, into nested objects. An
// exact key wins over a path, so keys that contain dots still match.
func lookup(v any, key string) any {
	obj, ok := v.(map[string]any)
	if !ok {
		return missing
	}
	if val, ok := obj[key]; ok {
		return val
	}
	head, rest, found := strings.Cut(key, ".")
	if !found {
		return missing
	}
	next, ok := obj[head]
	if !ok {
		return missing
	}
	return lookup(next, rest)
}

func equalJSON(want, got any) (bool, string) {
	if reflect.DeepEqual(normalise(want), normalise(got)) {
		return true, ""
	}
	return false, fmt.Sprintf("expected %s, got %s", quote(want), quote(got))
}

// normalise makes YAML and JSON values comparable: every number a float64,
// every map keyed by string.
func normalise(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = normalise(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = normalise(val)
		}
		return out
	}
	if n, ok := number(v); ok {
		if _, isText := v.(string); !isText {
			return n
		}
	}
	return v
}

func number(v any) (float64, bool) {
	switch t := v.(type) {
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case uint64:
		return float64(t), true
	case float64:
		return t, true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	}
	return 0, false
}

// text is a value as the text matchers see it: a string as itself, a number
// in its shortest form, anything else as JSON.
func text(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case missingValue:
		return ""
	}
	if n, ok := number(v); ok {
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	b, err := json.Marshal(jsonable(v))
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// quote renders a value for a failure message, cut to a readable length.
func quote(v any) string {
	if v == missing {
		return "nothing"
	}
	if v == nil {
		return "null"
	}
	s := text(v)
	if _, isText := v.(string); isText {
		s = strconv.Quote(s)
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// jsonable converts YAML's map[any]any (never produced by yaml.v3 for string
// keys, but possible for numeric ones) into something encoding/json takes.
func jsonable(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = jsonable(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[fmt.Sprint(k)] = jsonable(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = jsonable(val)
		}
		return out
	}
	return v
}

// decodeJSON decodes raw JSON for matching; nil or invalid JSON is nil.
func decodeJSON(raw json.RawMessage) any {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return v
}
