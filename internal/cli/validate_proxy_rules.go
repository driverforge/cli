package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/driverforge/cli/internal/auth"
	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeapi"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/errreport"
	"github.com/driverforge/cli/internal/luaignore"
	"github.com/driverforge/cli/internal/proxyrules"
)

// proxyRulesFetcher returns the client that fetches proxy rules. Variable so
// tests can run validate without reaching Driverforge.
var proxyRulesFetcher = func() proxyrules.Fetcher { return driverforgeapi.New() }

const proxyRulesTimeout = 10 * time.Second

// validateProxyRules checks the Lua against the commands and notifications
// Anvil documents for the configured proxies. The rules need a signed-in
// account; signed out, offline or rate limited, the check is skipped and says
// why. It runs in every build, so no failure to fetch the rules may stop one:
// anything unexpected is reported as a bug and the check skipped.
func validateProxyRules(ctx context.Context, fetcher proxyrules.Fetcher, cfg *driverforgeconfig.Config, program *luaProgram, report *validationOut) ([]proxyrules.Rules, error) {
	rules, err := loadProxyRules(ctx, fetcher, report)
	if err != nil || len(rules) == 0 {
		return nil, err
	}
	program.reportParseErrors(report)
	if program.parseErr {
		// Handlers in a file that doesn't parse can't be seen.
		return rules, nil
	}
	return rules, checkProxyRules(cfg, program, rules, report)
}

// loadProxyRules fetches the rules for the declared proxies, warning about
// any it couldn't get. Fuzzing sends the commands they document.
func loadProxyRules(ctx context.Context, fetcher proxyrules.Fetcher, report *validationOut) ([]proxyrules.Rules, error) {
	if len(report.DeclaredProxies) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, proxyRulesTimeout)
	defer cancel()
	result, err := proxyrules.Load(ctx, fetcher, "CONTROL4", report.DeclaredProxies)
	if err != nil {
		message, expected := proxyRulesUnavailable(err)
		if !expected {
			errreport.ReportQuietly(err, lastInvocation)
			message = "proxy commands and notifications weren't checked: Driverforge couldn't provide the proxy rules"
		}
		report.Warnings = append(report.Warnings, validationIssue{Code: "proxy_rules_unavailable", Message: message})
		return nil, nil
	}
	for _, proxy := range result.Unknown {
		report.Warnings = append(report.Warnings, validationIssue{Code: "proxy_rules_unknown", Proxy: proxy,
			Message: fmt.Sprintf("Driverforge has no rules for the %s proxy yet, so its commands and notifications weren't checked", proxy)})
	}
	return result.Rules, nil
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

// proxyRulesUnavailable words why the rules couldn't be had, and whether
// that was to be expected: signed out, offline, rate limited, the service
// down, or rules newer than this CLI reads. Anything else, such as the
// service rejecting the query, is a bug to report.
func proxyRulesUnavailable(err error) (string, bool) {
	const skipped = "proxy commands and notifications weren't checked"
	var unsupported proxyrules.ErrUnsupportedFormat
	var limited *driverforgeapi.RateLimitError
	var userErr *clierr.UserError
	var netErr net.Error
	switch {
	case errors.Is(err, auth.ErrNotLoggedIn):
		return skipped + ": sign in with `driverforge login` to check them", true
	case errors.As(err, &unsupported):
		return skipped + ": update driverforge to read the current proxy rules", true
	case errors.As(err, &limited):
		return skipped + ": Driverforge is rate limiting requests, so try again shortly", true
	case errors.Is(err, context.DeadlineExceeded):
		return skipped + ": Driverforge took too long to answer", true
	case errors.As(err, &netErr):
		return skipped + ": Driverforge couldn't be reached", true
	case errors.As(err, &userErr):
		return fmt.Sprintf("%s: %s", skipped, userErr.Message), true
	default:
		return "", false
	}
}
