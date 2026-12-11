package proxyrules

import (
	"fmt"
	"strings"
)

// Finding codes. They are a published contract: add new ones, never rename.
const (
	CodeCommandUnhandled         = "proxy_command_unhandled"
	CodeParamMissing             = "proxy_notification_param_missing"
	CodeNotificationUndocumented = "proxy_notification_undocumented"
	CodeParamUndocumented        = "proxy_notification_param_undocumented"
)

// Finding is one result of a check. Issue findings fail validation; the rest
// are warnings.
type Finding struct {
	Issue   bool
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
			if command.Required {
				findings = append(findings, Finding{
					Issue: true, Code: CodeCommandUnhandled, Name: command.Name, Proxy: proxy.Proxy, URL: command.URL,
					Message: fmt.Sprintf("the %s proxy sends %s, which no Lua handles in ReceivedFromProxy", proxy.Proxy, command.Name),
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
	at := Finding{File: send.File, Line: send.Line, Name: send.Name}
	if documented == nil {
		names := make([]string, len(rules))
		for i, r := range rules {
			names[i] = r.Proxy
		}
		at.Code = CodeNotificationUndocumented
		at.Message = fmt.Sprintf("%s is not a documented notification of %s", send.Name, strings.Join(names, ", "))
		return []Finding{at}
	}
	at.Proxy, at.URL = proxy.Proxy, documented.URL
	if !send.ParamsKnown {
		return nil
	}
	var findings []Finding
	sent := map[string]bool{}
	for _, key := range send.Params {
		sent[normalize(key)] = true
	}
	known := map[string]bool{}
	for _, param := range documented.Params {
		known[normalize(param.Name)] = true
		if param.Required && !sent[normalize(param.Name)] {
			f := at
			f.Issue, f.Code = true, CodeParamMissing
			f.Message = fmt.Sprintf("%s is sent without its required parameter %s", send.Name, param.Name)
			findings = append(findings, f)
		}
	}
	// A notification the guide documents without parameters may still take
	// some: the guides leave tables out. Only compare against a documented list.
	if len(documented.Params) == 0 {
		return findings
	}
	for _, key := range send.Params {
		if !known[normalize(key)] {
			f := at
			f.Code = CodeParamUndocumented
			f.Message = fmt.Sprintf("%s is sent with %s, which its documentation doesn't list", send.Name, key)
			findings = append(findings, f)
		}
	}
	return findings
}
