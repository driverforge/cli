package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/driverforge/cli/internal/auth"
	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeapi"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/proxyrules"
)

// proxyRulesFetcher returns the client that fetches proxy rules. Variable so
// tests can run validate without reaching Driverforge.
var proxyRulesFetcher = func() proxyrules.Fetcher { return driverforgeapi.New() }

const proxyRulesTimeout = 10 * time.Second

// validateProxyRules checks the Lua against the commands and notifications
// Anvil documents for the configured proxies. The rules need a signed-in
// account; without them validate still runs and says what it skipped.
func validateProxyRules(ctx context.Context, fetcher proxyrules.Fetcher, cfg *driverforgeconfig.Config, program *luaProgram, report *validationOut) []proxyrules.Rules {
	if len(report.TargetProxies) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, proxyRulesTimeout)
	defer cancel()
	result, err := proxyrules.Load(ctx, fetcher, "CONTROL4", report.TargetProxies, cfg.SupportedOS)
	if err != nil {
		report.Warnings = append(report.Warnings, validationIssue{Code: "proxy_rules_unavailable", Message: proxyRulesUnavailable(err)})
		return nil
	}
	for _, proxy := range result.Unknown {
		report.Warnings = append(report.Warnings, validationIssue{Code: "proxy_rules_unknown", Proxy: proxy,
			Message: fmt.Sprintf("there are no proxy rules for %q, so its commands and notifications weren't checked", proxy)})
	}
	if len(result.Rules) == 0 {
		return nil
	}
	program.reportParseErrors(report)
	if program.parseErr {
		// Handlers in a file that doesn't parse can't be seen.
		return result.Rules
	}
	driver := proxyrules.Driver{Handles: program.handles}
	for _, file := range program.files {
		if file.sdk {
			continue
		}
		for _, send := range file.analysis.ProxySends {
			if !send.Ignored {
				driver.Sends = append(driver.Sends, proxyrules.Send{File: file.relative, Line: send.Line, Name: send.Name, Params: send.Params, ParamsKnown: send.ParamsKnown})
			}
		}
	}
	findings, coverage := proxyrules.Check(result.Rules, driver)
	report.ProxyRules = coverage
	for _, finding := range findings {
		issue := validationIssue{Code: finding.Code, Message: finding.Message, File: finding.File, Line: finding.Line, Name: finding.Name, Proxy: finding.Proxy, URL: finding.URL}
		if finding.Issue {
			report.addIssue(issue)
		} else {
			report.Warnings = append(report.Warnings, issue)
		}
	}
	return result.Rules
}

func proxyRulesUnavailable(err error) string {
	const skipped = "proxy commands and notifications weren't checked"
	var unsupported proxyrules.ErrUnsupportedFormat
	var userErr *clierr.UserError
	switch {
	case errors.Is(err, auth.ErrNotLoggedIn):
		return skipped + ": sign in with `driverforge login` to check them"
	case errors.As(err, &unsupported):
		return skipped + ": update driverforge to read the current proxy rules"
	case errors.As(err, &userErr):
		return fmt.Sprintf("%s: %s", skipped, userErr.Message)
	default:
		return fmt.Sprintf("%s: %v", skipped, err)
	}
}
