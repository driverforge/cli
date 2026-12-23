package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/driverforge/cli/internal/definitions"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/errreport"
	"github.com/driverforge/cli/internal/luaignore"
	"github.com/driverforge/cli/internal/proxyrules"
)

// loadDefinitions fetches the platform definitions. Variable so tests can
// run validate without the release store.
var loadDefinitions = definitions.Load

const definitionsTimeout = 10 * time.Second

// runDefinitions loads the project's definitions at most once per run, for
// the proxy check, the OS check and fuzzing.
type runDefinitions struct {
	pin      string
	done     bool
	loaded   definitions.Loaded
	err      error
	reported bool
}

func newRunDefinitions(cfg *driverforgeconfig.Config) *runDefinitions {
	d := &runDefinitions{}
	if cfg != nil {
		d.pin = cfg.DefinitionsVersion
	}
	return d
}

func (d *runDefinitions) get(ctx context.Context) (definitions.Loaded, error) {
	if !d.done {
		ctx, cancel := context.WithTimeout(ctx, definitionsTimeout)
		defer cancel()
		d.loaded, d.err = loadDefinitions(ctx, definitions.Control4, d.pin)
		d.done = true
	}
	return d.loaded, d.err
}

// skipped is the warning for a check that couldn't run because the
// definitions couldn't be loaded. An unexpected failure is a bug, reported
// once however many checks it skips.
func (d *runDefinitions) skipped(code, what string) validationIssue {
	reason, expected := definitionsUnavailable(d.err)
	if !expected {
		if !d.reported {
			errreport.ReportQuietly(d.err, lastInvocation)
			d.reported = true
		}
		reason = "the Control4 definitions couldn't be read"
	}
	return validationIssue{Code: code, Message: what + ": " + reason}
}

// validateProxyRules checks the Lua against the commands and notifications
// the definitions document for the declared proxies. Offline with nothing
// cached, the check is skipped and says why. It runs in every build, so no
// failure to get the definitions may stop one: anything unexpected is
// reported as a bug and the check skipped.
func validateProxyRules(ctx context.Context, defs *runDefinitions, cfg *driverforgeconfig.Config, program *luaProgram, capabilities map[string]proxyrules.Capability, report *validationOut) ([]proxyrules.Rules, error) {
	rules := loadProxyRules(ctx, defs, report)
	if len(rules) == 0 {
		return nil, nil
	}
	program.reportParseErrors(report)
	if program.parseErr {
		// Handlers in a file that doesn't parse can't be seen.
		return rules, nil
	}
	return rules, checkProxyRules(cfg, program, rules, capabilities, report)
}

// loadProxyRules returns the rules for the declared proxies, warning about
// any it couldn't get. Fuzzing sends the commands they document.
func loadProxyRules(ctx context.Context, defs *runDefinitions, report *validationOut) []proxyrules.Rules {
	if len(report.DeclaredProxies) == 0 {
		return nil
	}
	loaded, err := defs.get(ctx)
	if err != nil {
		report.Warnings = append(report.Warnings, defs.skipped("proxy_rules_unavailable", "proxy commands and notifications weren't checked"))
		return nil
	}
	rules, unknown := loaded.Rules(report.DeclaredProxies)
	for _, proxy := range unknown {
		report.Warnings = append(report.Warnings, validationIssue{Code: "proxy_rules_unknown", Proxy: proxy,
			Message: fmt.Sprintf("the Control4 definitions have no rules for the %s proxy yet, so its commands and notifications weren't checked", proxy)})
	}
	return rules
}

// checkProxyRules checks the Lua against the proxies' rules.
func checkProxyRules(cfg *driverforgeconfig.Config, program *luaProgram, rules []proxyrules.Rules, capabilities map[string]proxyrules.Capability, report *validationOut) error {
	driver := proxyrules.Driver{Handles: program.handles, Capabilities: capabilities}
	owned := map[string]*luaSource{}
	for _, file := range program.files {
		if !file.owned() {
			continue
		}
		owned[file.relative] = file
		for _, send := range file.analysis.ProxySends {
			// Below 1000, SendToProxy sends a command over a connection, not
			// a notification to a proxy.
			if send.BindingKnown && send.Binding < 1000 {
				continue
			}
			driver.Sends = append(driver.Sends, proxyrules.Send{File: file.relative, Line: send.Line, Name: send.Name, Params: send.Params, ParamsKnown: send.ParamsKnown})
		}
	}
	findings, coverage := proxyrules.Check(rules, driver)
	report.ProxyRules = coverage
	for _, finding := range findings {
		if file := owned[finding.File]; file != nil && file.ignores.Use(finding.Line, luaignore.Proxy, finding.Name) {
			continue
		}
		// Every proxy finding is a warning: a driver implements its proxy a
		// command at a time, and what's left is what these list.
		report.Warnings = append(report.Warnings, validationIssue{Code: finding.Code, Message: finding.Message, File: finding.File,
			Line: finding.Line, Name: finding.Name, Proxy: finding.Proxy, URL: finding.URL})
	}
	program.reportUnusedIgnores(luaignore.Proxy, report)
	return nil
}

// definitionsUnavailable words why the definitions couldn't be had, and
// whether that was to be expected: offline with nothing cached, none
// published, or a format newer than this CLI reads. Anything else, such as a
// release that fails verification, is a bug to report.
func definitionsUnavailable(err error) (string, bool) {
	var unsupported definitions.ErrUnsupportedFormat
	var notPublished definitions.ErrNotPublished
	var netErr net.Error
	switch {
	case errors.As(err, &unsupported):
		return "update driverforge to read the current Control4 definitions", true
	case errors.As(err, &notPublished) && notPublished.Version != "":
		return fmt.Sprintf("Control4 definitions %s, which .driverforge/config.json pins, aren't published; run `driverforge upgrade` to pin the latest", notPublished.Version), true
	case errors.As(err, &notPublished):
		return "no Control4 definitions are published yet", true
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr):
		return "the Control4 definitions couldn't be downloaded, and none are cached", true
	default:
		return "", false
	}
}
