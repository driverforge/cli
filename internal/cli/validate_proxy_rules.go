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
	"github.com/driverforge/cli/pkg/c4api"
)

// loadDefinitions fetches the platform definitions. Variable so tests can
// run validate without the release store.
var loadDefinitions = definitions.Load

const definitionsTimeout = 10 * time.Second

// runDefinitions loads the project's definitions at most once per run, for
// the proxy check, the OS check and fuzzing.
type runDefinitions struct {
	pin    string
	done   bool
	loaded definitions.Loaded
	err    error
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

// apiVersions is the API versions table the OS check uses: the definitions'
// when they're available, otherwise the one built into the CLI.
func (d *runDefinitions) apiVersions(ctx context.Context) (c4api.VersionTable, error) {
	if loaded, err := d.get(ctx); err == nil {
		return loaded.API, nil
	}
	return c4api.Embedded()
}

// validateProxyRules checks the Lua against the commands and notifications
// the definitions document for the declared proxies. Offline with nothing
// cached, the check is skipped and says why. It runs in every build, so no
// failure to get the definitions may stop one: anything unexpected is
// reported as a bug and the check skipped.
func validateProxyRules(ctx context.Context, defs *runDefinitions, cfg *driverforgeconfig.Config, program *luaProgram, report *validationOut) ([]proxyrules.Rules, error) {
	rules := loadProxyRules(ctx, defs, report)
	if len(rules) == 0 {
		return nil, nil
	}
	program.reportParseErrors(report)
	if program.parseErr {
		// Handlers in a file that doesn't parse can't be seen.
		return rules, nil
	}
	return rules, checkProxyRules(cfg, program, rules, report)
}

// loadProxyRules returns the rules for the declared proxies, warning about
// any it couldn't get. Fuzzing sends the commands they document.
func loadProxyRules(ctx context.Context, defs *runDefinitions, report *validationOut) []proxyrules.Rules {
	if len(report.DeclaredProxies) == 0 {
		return nil
	}
	loaded, err := defs.get(ctx)
	if err != nil {
		message, expected := definitionsUnavailable(err)
		if !expected {
			errreport.ReportQuietly(err, lastInvocation)
			message = "proxy commands and notifications weren't checked: the Control4 definitions couldn't be read"
		}
		report.Warnings = append(report.Warnings, validationIssue{Code: "proxy_rules_unavailable", Message: message})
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
func checkProxyRules(cfg *driverforgeconfig.Config, program *luaProgram, rules []proxyrules.Rules, report *validationOut) error {
	driver := proxyrules.Driver{Handles: program.handles}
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
	const skipped = "proxy commands and notifications weren't checked"
	var unsupported definitions.ErrUnsupportedFormat
	var notPublished definitions.ErrNotPublished
	var netErr net.Error
	switch {
	case errors.As(err, &unsupported):
		return skipped + ": update driverforge to read the current Control4 definitions", true
	case errors.As(err, &notPublished) && notPublished.Version != "":
		return fmt.Sprintf("%s: Control4 definitions %s, which .driverforge/config.json pins, aren't published; run `driverforge upgrade` to pin the latest", skipped, notPublished.Version), true
	case errors.As(err, &notPublished):
		return skipped + ": no Control4 definitions are published yet", true
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr):
		return skipped + ": the Control4 definitions couldn't be downloaded, and none are cached", true
	default:
		return "", false
	}
}
