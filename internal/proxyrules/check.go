package proxyrules

import (
	"fmt"
)

// Finding codes. They are a published contract: add new ones, never rename.
const (
	CodeCommandUnhandled = "proxy_command_unhandled"
	CodeParamMissing     = "proxy_notification_param_missing"
)

// Finding is one result of a check.
type Finding struct {
	Code    string
	Message string
	File    string
	Line    int
	Name    string
	Proxy   string
	URL     string
}

// Send is a C4:SendToProxy call found in the driver's Lua.
type Send struct {
	File        string
	Line        int
	Name        string
	Params      []string
	ParamsKnown bool
}

// Driver is what the checks need to know about the driver under test.
type Driver struct {
	// Handles reports whether the Lua names a command anywhere, as a string,
	// field or function name.
	Handles func(name string) bool
	Sends   []Send
	// Capabilities are the ones driver.xml declares, by lower-case name.
	Capabilities map[string]Capability
}

// Coverage summarises one proxy's documented commands against the driver.
type Coverage struct {
	Proxy     string   `json:"proxy"`
	Title     string   `json:"title"`
	Source    string   `json:"source"`
	Commands  int      `json:"commands"`
	Handled   int      `json:"handled"`
	Unhandled []string `json:"unhandled"`
}

// Check applies every proxy's rules to the driver.
func Check(rules []Rules, driver Driver) ([]Finding, []Coverage) {
	var findings []Finding
	coverage := make([]Coverage, 0, len(rules))
	for _, proxy := range rules {
		summary := Coverage{Proxy: proxy.Proxy, Title: proxy.Title, Source: proxy.Source.URL, Commands: len(proxy.Commands), Unhandled: []string{}}
		for _, command := range proxy.Commands {
			if handled(driver, command) {
				summary.Handled++
				continue
			}
			summary.Unhandled = append(summary.Unhandled, command.Name)
			if name, capability, set := command.declaredBy(driver.Capabilities); set {
				findings = append(findings, Finding{
					Code: CodeCommandUnhandled, Name: command.Name, Proxy: proxy.Proxy, URL: command.URL,
					File: capability.File, Line: capability.Line,
					Message: fmt.Sprintf("driver.xml sets %s, so the %s proxy sends %s, which no Lua handles in ReceivedFromProxy", name, proxy.Proxy, command.Name),
				})
			}
		}
		coverage = append(coverage, summary)
	}
	for _, send := range driver.Sends {
		findings = append(findings, checkSend(rules, send)...)
	}
	return findings, coverage
}

func handled(driver Driver, command Message) bool {
	for _, name := range command.names() {
		if driver.Handles(name) {
			return true
		}
	}
	return false
}

// checkSend checks a notification against what its guide makes mandatory:
// its required parameters. A notification no guide documents may be the
// driver's own, so it isn't a finding, and nor is an extra parameter.
func checkSend(rules []Rules, send Send) []Finding {
	var proxy *Rules
	var documented *Message
	for i := range rules {
		for j := range rules[i].Notifications {
			if rules[i].Notifications[j].matches(send.Name) {
				proxy, documented = &rules[i], &rules[i].Notifications[j]
				break
			}
		}
		if documented != nil {
			break
		}
	}
	if documented == nil || !send.ParamsKnown {
		return nil
	}
	sent := map[string]bool{}
	for _, key := range send.Params {
		sent[normalize(key)] = true
	}
	var findings []Finding
	for _, param := range documented.Params {
		if param.Required && !sent[normalize(param.Name)] {
			findings = append(findings, Finding{
				Code: CodeParamMissing, File: send.File, Line: send.Line, Name: send.Name,
				Proxy: proxy.Proxy, URL: documented.URL,
				Message: fmt.Sprintf("%s is sent without its required parameter %s", send.Name, param.Name),
			})
		}
	}
	return findings
}
