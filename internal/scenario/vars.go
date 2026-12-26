package scenario

import (
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

var (
	varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// placeholder is ${name}, or ${mock.<name>.host}, which the CLI defines
	// as the address the controller reaches a device mock at. A doubled $
	// ($${) escapes it.
	placeholder = regexp.MustCompile(`\$?\$\{([A-Za-z_][A-Za-z0-9_]*|mock\.[A-Za-z_][A-Za-z0-9_]*\.host)\}`)
)

// mockHost is the variable the CLI defines for each device mock.
var mockHost = regexp.MustCompile(`^mock\.([A-Za-z_][A-Za-z0-9_]*)\.host$`)

// IsMockHost reports whether a variable is a ${mock.<name>.host}.
func IsMockHost(name string) bool { return mockHost.MatchString(name) }

// MockHosts lists the device mocks whose ${mock.<name>.host} the scenario
// uses, once each.
func (s *Scenario) MockHosts() []string {
	var names []string
	seen := map[string]bool{}
	for _, raw := range s.Steps {
		for _, ref := range refs(&raw.node) {
			if m := mockHost.FindStringSubmatch(ref); m != nil && !seen[m[1]] {
				seen[m[1]] = true
				names = append(names, m[1])
			}
		}
	}
	return names
}

// resolved reports whether s has no placeholders left to substitute.
func resolved(s string) bool {
	for _, m := range placeholder.FindAllString(s, -1) {
		if !strings.HasPrefix(m, "$$") {
			return false
		}
	}
	return true
}

// expand substitutes ${name} in s. An escaped $${name} becomes ${name}.
func expand(s string, vars map[string]string) (string, error) {
	var missingVar string
	out := placeholder.ReplaceAllStringFunc(s, func(m string) string {
		if strings.HasPrefix(m, "$$") {
			return m[1:]
		}
		name := m[2 : len(m)-1]
		v, ok := vars[name]
		if !ok && missingVar == "" {
			missingVar = name
		}
		return v
	})
	if missingVar != "" {
		return "", fmt.Errorf("${%s} has no value", missingVar)
	}
	return out, nil
}

// refs lists the variables a node uses, in order, once each.
func refs(n *yaml.Node) []string {
	var out []string
	seen := map[string]bool{}
	walk(n, func(s *yaml.Node) {
		for _, m := range placeholder.FindAllStringSubmatch(s.Value, -1) {
			if strings.HasPrefix(m[0], "$$") || seen[m[1]] {
				continue
			}
			seen[m[1]] = true
			out = append(out, m[1])
		}
	})
	return out
}

// substitute expands placeholders in every scalar, keys included. A value
// that was only a placeholder takes the variable's YAML type, so
// `between: [${lo}, ${hi}]` compares numbers.
func substitute(n *yaml.Node, vars map[string]string) error {
	var err error
	walk(n, func(s *yaml.Node) {
		if err != nil || !strings.Contains(s.Value, "${") {
			return
		}
		var v string
		if v, err = expand(s.Value, vars); err != nil {
			return
		}
		s.Value = v
		if s.Style == 0 && s.Tag == "!!str" {
			// Re-resolve a plain scalar's type from its new text.
			s.Tag = ""
		}
	})
	return err
}

func walk(n *yaml.Node, fn func(*yaml.Node)) {
	if n.Kind == yaml.ScalarNode {
		fn(n)
		return
	}
	for _, c := range n.Content {
		walk(c, fn)
	}
}

func cloneNode(n *yaml.Node) *yaml.Node {
	c := *n
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		c.Content[i] = cloneNode(child)
	}
	return &c
}
