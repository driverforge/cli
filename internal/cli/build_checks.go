package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/pkg/c4z"
	"github.com/spf13/cobra"
)

// buildCheckList is what every build checks. The proxy check needs the
// proxy rules, cached for an hour and kept for when Driverforge can't be
// reached; signed out with none cached, it's skipped. Fuzzing is slow, so
// it is `driverforge fuzz`'s.
var buildCheckList = validationChecks{proxies: true, os: true, xml: true, names: true}

// flagNoChecks skips the checks a build runs.
var flagNoChecks bool

func addNoChecksFlag(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&flagNoChecks, "no-checks", false, "skip the driver checks every build runs: proxies, OS compatibility, driver.xml and names")
}

// builtDriver is a build's result with what its checks found.
type builtDriver struct {
	c4z.Result
	// checks is what the OS, driver.xml and names checks found; nil under
	// --no-checks.
	checks *validationOut
	dryRun bool
}

// runBuildChecks runs buildCheckList on the project being built. Severity is
// the finding's, as in validate: an error fails the build before packaging,
// a warning doesn't, unless --warnings-as-errors.
func runBuildChecks(ctx context.Context, opts c4z.Options) (*validationOut, error) {
	if flagNoChecks {
		return nil, nil
	}
	proj, err := requireProjectManifest(flagProjectDir, opts.ManifestPath)
	if err != nil {
		return nil, err
	}
	cfg, err := driverforgeconfig.Load(proj.Dir)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		cfg = &driverforgeconfig.Config{}
	}
	report, err := runValidation(ctx, proj, cfg, buildCheckList, nopProgress{})
	if err != nil {
		return nil, err
	}
	if len(report.Issues) > 0 || opts.WarningsAsErrors && len(findingWarnings(report)) > 0 {
		return &report, buildChecksErr(report)
	}
	return &report, nil
}

// buildChecksErr fails a build on its checks. Like fuzz's failure, it
// carries the report for structured output and is silent in text, where the
// findings are listed after the frame.
func buildChecksErr(report validationOut) error {
	failure := newCmdErr(codeValidationFailed, "Driver checks failed", "fix the findings listed, or build with --no-checks to skip the checks").
		with("validation", report)
	if !structured() {
		return clierr.AsFatal(silentExit(failure.exit()))
	}
	return clierr.AsFatal(failure.asUserError())
}

// findingWarnings are the warnings that are findings in the driver, not
// tips about a check that didn't run or a proxy Driverforge has no rules for.
func findingWarnings(report validationOut) []validationIssue {
	var out []validationIssue
	for _, warning := range report.Warnings {
		if _, skip := skippedChecks[warning.Code]; !skip && warning.Code != "proxy_rules_unknown" {
			out = append(out, warning)
		}
	}
	return out
}

// checksRow is the build frame's summary of its checks.
func checksRow(report *validationOut) string {
	errs, warns := len(report.Issues), len(findingWarnings(*report))
	switch {
	case errs > 0 && warns > 0:
		return fmt.Sprintf("✗ %s, %s", count(errs, "error"), count(warns, "warning"))
	case errs > 0:
		return "✗ " + count(errs, "error")
	case warns > 0:
		return "⚠ " + count(warns, "warning")
	}
	return "✓ passed"
}

// renderBuildChecks lists a build's check findings after its frame, as
// validate lists them.
func renderBuildChecks(out io.Writer, report *validationOut) {
	if report == nil || len(report.Issues) == 0 && len(findingWarnings(*report)) == 0 {
		return
	}
	renderValidationResults(out, *report)
}
