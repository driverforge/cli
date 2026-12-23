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

// CapabilityLink ties a command to a capability its guide says it depends
// on: a "gate" when the proxy only sends the command if the capability is
// set, "values" when a parameter's values come from it.
type CapabilityLink struct {
	Capability string `json:"capability"`
	Kind       string `json:"kind"`
	Evidence   string `json:"evidence"`
}

// Message is a documented command or notification.
type Message struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
	URL     string   `json:"url"`
	Since   string   `json:"since,omitempty"`
	Params  []Param  `json:"params"`
	// Capabilities a driver.xml declaring any of which must handle the
	// command. A command without any is never required.
	Capabilities []CapabilityLink `json:"capabilities,omitempty"`
}

// DocumentedCapability is a capability the proxy's guide documents.
type DocumentedCapability struct {
	Name string `json:"name"`
	URL  string `json:"url"`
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
	Capabilities  []DocumentedCapability `json:"capabilities,omitempty"`
	Commands      []Message              `json:"commands"`
	Notifications []Message              `json:"notifications"`
}

// Capability is one the driver's driver.xml declares.
type Capability struct {
	Value    string
	File     string
	Line     int
	Children int
}

// Set reports whether the capability promises anything: a value other than
// false, 0 or nothing, or a structure of child elements.
func (c Capability) Set() bool {
	if c.Children > 0 {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(c.Value)) {
	case "", "false", "0", "no":
		return false
	}
	return true
}

// declaredBy returns the first capability the driver sets that expects the
// command, if any.
func (m Message) declaredBy(declared map[string]Capability) (string, Capability, bool) {
	for _, link := range m.Capabilities {
		if c, ok := declared[strings.ToLower(link.Capability)]; ok && c.Set() {
			return link.Capability, c, true
		}
	}
	return "", Capability{}, false
}

// Reachable returns the rules without the commands the driver's capabilities
// rule out: a command tied to capabilities the driver doesn't set is one
// Director never sends it. The input is left as it was.
func Reachable(rules []Rules, declared map[string]Capability) []Rules {
	out := make([]Rules, len(rules))
	for i, proxy := range rules {
		out[i] = proxy
		out[i].Commands = nil
		for _, command := range proxy.Commands {
			if _, _, set := command.declaredBy(declared); len(command.Capabilities) == 0 || set {
				out[i].Commands = append(out[i].Commands, command)
			}
		}
	}
	return out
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
