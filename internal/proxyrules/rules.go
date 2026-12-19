// Package proxyrules checks a driver against a proxy's rules: the commands
// the proxy sends it and the notifications it sends back. The rules come
// from the platform's definitions (internal/definitions).
package proxyrules

import (
	"regexp"
	"strings"
)

// Param is one documented parameter of a command or notification.
type Param struct {
	Name     string `json:"name"`
	Type     string `json:"type,omitempty"`
	Required bool   `json:"required"`
}

// Message is a documented command or notification.
type Message struct {
	Name     string   `json:"name"`
	Aliases  []string `json:"aliases,omitempty"`
	URL      string   `json:"url"`
	Since    string   `json:"since,omitempty"`
	Params   []Param  `json:"params"`
	Required bool     `json:"required,omitempty"`
}

// Rules is the rule document for one proxy.
type Rules struct {
	Proxy   string   `json:"proxy"`
	Aliases []string `json:"aliases,omitempty"`
	Title   string   `json:"title"`
	Source  struct {
		URL      string `json:"url"`
		Revision string `json:"revision"`
	} `json:"source"`
	Commands      []Message `json:"commands"`
	Notifications []Message `json:"notifications"`
}

var separators = regexp.MustCompile(`[\s_-]+`)

// normalize compares names the way the guides and drivers both spell them:
// case-insensitive, with spaces, hyphens and underscores alike.
func normalize(name string) string {
	return separators.ReplaceAllString(strings.ToUpper(strings.TrimSpace(name)), "_")
}

func (m Message) names() []string {
	return append([]string{m.Name}, m.Aliases...)
}

func (m Message) matches(name string) bool {
	for _, candidate := range m.names() {
		if normalize(candidate) == normalize(name) {
			return true
		}
	}
	return false
}
