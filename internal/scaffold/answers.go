package scaffold

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const (
	Boolean     = "boolean"
	Select      = "select"
	MultiSelect = "multiselect"
)

func (m Manifest) validate() error {
	for _, name := range m.Declared() {
		v := m.Variables[name]
		switch v.Type {
		case "", "string", Boolean:
		case Select, MultiSelect:
			if len(v.Choices) == 0 || slices.Contains(v.Choices, "") {
				return fmt.Errorf("scaffold: %s requires nonempty choices", name)
			}
		default:
			return fmt.Errorf("scaffold: %s has unknown type %q", name, v.Type)
		}
		if v.Default != nil {
			if _, err := v.answer(v.Default); err != nil {
				return fmt.Errorf("scaffold: default for %s: %w", name, err)
			}
		}
		if err := m.validateCondition(v.When); err != nil {
			return fmt.Errorf("scaffold: condition for %s: %w", name, err)
		}
	}
	for file, rule := range m.Files {
		if !safeRel(file) || file == ManifestName {
			return fmt.Errorf("scaffold: invalid file rule path %q", file)
		}
		if err := m.validateCondition(rule.When); err != nil {
			return fmt.Errorf("scaffold: condition for %s: %w", file, err)
		}
	}
	return nil
}

func (m Manifest) validateCondition(condition Condition) error {
	for name, value := range condition {
		v, ok := m.Variables[name]
		if !ok {
			return fmt.Errorf("unknown variable %q", name)
		}
		if v.Type == MultiSelect {
			v.Type = Select
		}
		switch value.(type) {
		case string, bool:
			if parsed, err := v.answer(value); err == nil && parsed == value {
				continue
			}
		}
		return fmt.Errorf("invalid match value for %q", name)
	}
	return nil
}

func (c Condition) matches(vars map[string]any) bool {
	for name, want := range c {
		switch got := vars[name].(type) {
		case []string:
			value, ok := want.(string)
			if !ok || !slices.Contains(got, value) {
				return false
			}
		case string:
			if value, ok := want.(string); !ok || got != value {
				return false
			}
		case bool:
			if value, ok := want.(bool); !ok || got != value {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (v Variable) answer(raw any) (any, error) {
	switch v.Type {
	case Boolean:
		switch value := raw.(type) {
		case bool:
			return value, nil
		case string:
			switch strings.ToLower(value) {
			case "yes", "true":
				return true, nil
			case "no", "false":
				return false, nil
			}
		}
		return nil, fmt.Errorf("expected yes or no")
	case MultiSelect:
		choices, err := v.multiple(raw)
		if err != nil {
			return nil, err
		}
		seen := make(map[string]bool)
		for _, choice := range choices {
			if !slices.Contains(v.Choices, choice) || seen[choice] {
				return nil, fmt.Errorf("invalid or duplicate choice %q; choose from %s", choice, strings.Join(v.Choices, ", "))
			}
			seen[choice] = true
		}
		return choices, nil
	default:
		value, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("expected text")
		}
		if v.Type == Select && value != "" && !slices.Contains(v.Choices, value) {
			return nil, fmt.Errorf("choose from %s", strings.Join(v.Choices, ", "))
		}
		return value, nil
	}
}

func (v Variable) multiple(raw any) ([]string, error) {
	switch value := raw.(type) {
	case []string:
		return value, nil
	case []any:
		choices := make([]string, 0, len(value))
		for _, item := range value {
			choice, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("expected an array of text choices")
			}
			choices = append(choices, choice)
		}
		return choices, nil
	case string:
		if strings.HasPrefix(value, "[") {
			var choices []string
			if err := json.Unmarshal([]byte(value), &choices); err != nil {
				return nil, fmt.Errorf("invalid choices: %w", err)
			}
			return choices, nil
		}
		if value == "" {
			return []string{}, nil
		}
		return strings.Split(value, ","), nil
	default:
		return nil, fmt.Errorf("expected a list of choices")
	}
}

func answerText(v any) string {
	switch value := v.(type) {
	case []string:
		return strings.Join(value, ",")
	case bool:
		return strconv.FormatBool(value)
	case string:
		return value
	default:
		return ""
	}
}

func zeroAnswer(v Variable) any {
	switch v.Type {
	case Boolean:
		return false
	case MultiSelect:
		return []string{}
	default:
		return ""
	}
}

// Resolve evaluates dependencies before each question. A nil ask callback
// collects the currently answerable required questions for non-interactive use.
func Resolve(m Manifest, builtins map[string]string, supplied map[string]any, ask func(string, Variable) (any, error)) (map[string]any, []string, error) {
	vars := make(map[string]any, len(builtins)+len(m.Variables))
	for k, v := range builtins {
		vars[k] = v
	}
	for name := range supplied {
		if _, ok := m.Variables[name]; !ok {
			return nil, nil, fmt.Errorf("scaffold: this template has no variable %q (it accepts: %s)", name, strings.Join(m.Declared(), ", "))
		}
	}
	resolver := answerResolver{
		manifest: m, supplied: supplied, ask: ask, vars: vars,
		visiting: make(map[string]bool), done: make(map[string]bool),
	}
	for _, name := range m.Declared() {
		if err := resolver.resolve(name); err != nil {
			return nil, nil, err
		}
	}
	return vars, resolver.missing, nil
}

type answerResolver struct {
	manifest Manifest
	supplied map[string]any
	ask      func(string, Variable) (any, error)
	vars     map[string]any
	visiting map[string]bool
	done     map[string]bool
	missing  []string
}

func (r *answerResolver) resolve(name string) error {
	if r.done[name] {
		return nil
	}
	if r.visiting[name] {
		return fmt.Errorf("scaffold: cyclic template question dependency at %q", name)
	}
	r.visiting[name] = true
	v := r.manifest.Variables[name]
	deps := make([]string, 0, len(v.When))
	for dep := range v.When {
		deps = append(deps, dep)
	}
	sort.Strings(deps)
	for _, dep := range deps {
		if err := r.resolve(dep); err != nil {
			return err
		}
	}
	if v.When.matches(r.vars) {
		if err := r.resolveAnswer(name, v); err != nil {
			return err
		}
	}
	delete(r.visiting, name)
	r.done[name] = true
	return nil
}

func (r *answerResolver) resolveAnswer(name string, v Variable) error {
	raw, provided := r.supplied[name]
	if !provided {
		raw = v.Default
		if raw == nil && r.ask != nil && v.needsPrompt() {
			var err error
			raw, err = r.ask(name, v)
			if err != nil {
				return err
			}
		}
	}
	value := zeroAnswer(v)
	if raw != nil {
		var err error
		value, err = v.answer(raw)
		if err != nil {
			return fmt.Errorf("scaffold: %s: %w", name, err)
		}
	}
	if v.Required && (raw == nil || answerText(value) == "") {
		r.missing = append(r.missing, name)
	} else {
		r.vars[name] = value
	}
	return nil
}

func (v Variable) needsPrompt() bool {
	switch v.Type {
	case Boolean, Select, MultiSelect:
		return true
	default:
		return v.Required
	}
}
