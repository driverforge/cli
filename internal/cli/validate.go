package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/internal/proxyrules"
	"github.com/driverforge/cli/pkg/c4api"
	"github.com/spf13/cobra"
)

type validationIssue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Call    string `json:"call,omitempty"`
	Since   string `json:"since,omitempty"`
	Name    string `json:"name,omitempty"`
	Proxy   string `json:"proxy,omitempty"`
	URL     string `json:"url,omitempty"`
	// Seed replays the fuzz session that found the issue.
	Seed int64 `json:"seed,omitempty"`
}

type validationOut struct {
	Valid           bool              `json:"valid"`
	MinimumOS       string            `json:"minimum_os,omitempty"`
	RequiredByCalls string            `json:"required_by_calls,omitempty"`
	DeclaredProxies []string          `json:"declared_proxies"`
	TargetProxies   []string          `json:"target_proxies"`
	Issues          []validationIssue `json:"issues"`
	Warnings        []validationIssue `json:"warnings"`
	// ProxyRules is how much of each proxy's documented commands the driver
	// handles, when Anvil's proxy rules were available.
	ProxyRules []proxyrules.Coverage `json:"proxy_rules,omitempty"`
	Fuzz       *fuzzOut              `json:"fuzz,omitempty"`
}

// addIssue records an issue once: checks that share parsed Lua each report a
// file that fails to parse.
func (r *validationOut) addIssue(issue validationIssue) {
	same := func(other validationIssue) bool {
		if issue.Code == "lua_parse_error" {
			// Each check's parser words the error differently.
			return other.Code == issue.Code && other.File == issue.File
		}
		return other == issue
	}
	if !slices.ContainsFunc(r.Issues, same) {
		r.Issues = append(r.Issues, issue)
	}
}

// validationChecks selects which checks a validate run performs.
type validationChecks struct {
	proxies, os, xml, globals bool
	fuzz                      *fuzzOptions
}

var allValidationChecks = validationChecks{proxies: true, os: true, xml: true, globals: true}

func newValidateCmd() *cobra.Command {
	var manifest string
	var versions bool
	var fuzz fuzzOptions
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate the driver's proxies, Control4 OS compatibility, driver.xml and globals",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			checks := allValidationChecks
			if err := fuzz.check(cmd); err != nil {
				return err
			}
			if fuzz.enabled {
				checks.fuzz = &fuzz
			}
			return validateProject(cmd, manifest, checks)
		},
	}
	fuzz.flags(cmd)
	cmd.PersistentFlags().StringVar(&manifest, "c4zproj", "", "path to the driver manifest (auto-detected when omitted)")
	osCmd := &cobra.Command{
		Use:   "os",
		Short: "Check Lua calls against the project's supported Control4 OS",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if versions {
				return c4api.WriteVersions(cmd.OutOrStdout())
			}
			return validateProject(cmd, manifest, validationChecks{os: true})
		},
	}
	osCmd.Flags().BoolVar(&versions, "api-versions", false, "write the generated DriverWorks API versions as JSON")
	xmlCmd := &cobra.Command{
		Use:   "xml",
		Short: "Check driver.xml's properties, actions and conditionals against the Lua",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return validateProject(cmd, manifest, validationChecks{xml: true})
		},
	}
	globalsCmd := &cobra.Command{
		Use:   "globals",
		Short: "Report reads of globals that no build defines",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return validateProject(cmd, manifest, validationChecks{globals: true})
		},
	}
	proxiesCmd := &cobra.Command{
		Use:   "proxies",
		Short: "Check the driver's proxies and the commands and notifications it exchanges with them",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return validateProject(cmd, manifest, validationChecks{proxies: true})
		},
	}
	cmd.AddCommand(osCmd, xmlCmd, globalsCmd, proxiesCmd)
	return cmd
}

func validateProject(cmd *cobra.Command, manifest string, checks validationChecks) error {
	proj, err := requireProjectManifest(flagProjectDir, manifest)
	if err != nil {
		return err
	}
	cfg, err := driverforgeconfig.Load(proj.Dir)
	if err != nil {
		return err
	}
	if cfg == nil {
		cfg = &driverforgeconfig.Config{}
	}
	report := validationOut{
		Issues: []validationIssue{}, Warnings: []validationIssue{},
	}
	var program *luaProgram
	var rules []proxyrules.Rules
	lua := func() (*luaProgram, error) {
		if program != nil {
			return program, nil
		}
		var err error
		program, err = loadLuaProgram(proj, cfg)
		return program, err
	}
	if checks.proxies {
		if err := validateProxies(proj, cfg.Proxies, &report); err != nil {
			return err
		}
		if cfg.Proxies != nil {
			program, err := lua()
			if err != nil {
				return err
			}
			rules = validateProxyRules(cmd.Context(), proxyRulesFetcher(), cfg, program, &report)
		}
	}
	if checks.os {
		if err := validateOS(proj, cfg, &report); err != nil {
			return err
		}
	}
	if checks.xml || checks.globals {
		program, err := lua()
		if err != nil {
			return err
		}
		if checks.xml {
			xmlFile, xml, err := readDriverXML(proj)
			if err != nil {
				return err
			}
			if err := validateXML(xmlFile, xml, program, &report); err != nil {
				return err
			}
		}
		if checks.globals {
			validateGlobals(program, &report)
		}
	}
	if checks.fuzz != nil {
		if err := runFuzz(cmd, proj, cfg, *checks.fuzz, rules, &report); err != nil {
			return err
		}
	}
	report.Valid = len(report.Issues) == 0
	if !report.Valid {
		return validationFailure(cmd, report)
	}
	return emit(cmd, report, func(out io.Writer) error {
		renderValidation(out, report)
		return nil
	})
}

// readDriverXML returns driver.xml's project-relative path and contents.
func readDriverXML(proj project.Project) (string, []byte, error) {
	file := filepath.Join(proj.SrcDir, "driver.xml")
	xml, err := os.ReadFile(file)
	if err != nil {
		return "", nil, clierr.WithCode(clierr.Wrap(err, "couldn't read driver.xml", "check the driver source directory"), codeInvalidConfig)
	}
	relative, err := filepath.Rel(proj.Dir, file)
	if err != nil {
		return "", nil, err
	}
	return filepath.ToSlash(relative), xml, nil
}

func validateProxies(proj project.Project, targets []string, report *validationOut) error {
	if err := validateCompatibility(driverforgeconfig.Compatibility{Proxies: targets}); err != nil {
		return clierr.WithCode(clierr.Wrap(err, "invalid project proxies", "check proxies in .driverforge/config.json"), codeInvalidConfig)
	}
	file, xml, err := readDriverXML(proj)
	if err != nil {
		return err
	}
	authored, err := readAuthoredCompatibility(xml)
	if err != nil {
		return err
	}
	report.DeclaredProxies = authored.Proxies
	report.TargetProxies = proxySet(targets)
	if targets == nil {
		report.Warnings = append(report.Warnings, validationIssue{
			Code: "proxies_undeclared", Message: "set proxies in .driverforge/config.json to check the driver's proxy types",
		})
		return nil
	}
	report.Issues = append(report.Issues, proxyDifferences(file, report.TargetProxies, authored.Proxies)...)
	return nil
}

func proxySet(proxies []string) []string {
	set := slices.Clone(proxies)
	slices.Sort(set)
	return slices.Compact(set)
}

func proxyDifferences(file string, targets, declared []string) []validationIssue {
	var issues []validationIssue
	for _, target := range targets {
		if !slices.Contains(declared, target) {
			issues = append(issues, validationIssue{Code: "proxy_missing", Message: fmt.Sprintf("configured proxy %q is absent from driver.xml", target), File: file})
		}
	}
	for _, proxy := range declared {
		if !slices.Contains(targets, proxy) {
			issues = append(issues, validationIssue{Code: "proxy_unconfigured", Message: fmt.Sprintf("driver.xml declares proxy %q which is absent from project config", proxy), File: file})
		}
	}
	return issues
}

func validationFailure(cmd *cobra.Command, report validationOut) error {
	if !structured() {
		renderValidation(textOut(cmd), report)
	}
	return newCmdErr(codeValidationFailed, "driver checks failed", "fix the reported files, or correct driver.xml or .driverforge/config.json where they declare the wrong thing").
		with("validation", report).asUserError()
}

func renderValidation(out io.Writer, report validationOut) {
	for _, issue := range report.Issues {
		fmt.Fprintln(out, "✗ "+validationMessage(issue))
	}
	for _, warning := range report.Warnings {
		fmt.Fprintln(out, "⚠ "+validationMessage(warning))
	}
	if fuzz := report.Fuzz; fuzz != nil {
		fmt.Fprintf(out, "Fuzzed %d session(s) of %d steps", fuzz.Sessions, fuzz.Steps)
		if len(fuzz.FailedSeeds) > 0 {
			fmt.Fprintf(out, "; %d failed. Replay one with: driverforge validate --fuzz --seed %d", len(fuzz.FailedSeeds), fuzz.FailedSeeds[0])
		}
		fmt.Fprintln(out)
		if fuzz.Trace != nil {
			fmt.Fprintf(out, "Steps of seed %d:\n", fuzz.Trace.Seed)
			for _, step := range fuzz.Trace.Steps {
				fmt.Fprintln(out, "  "+step)
			}
		}
	}
	if report.Valid {
		fmt.Fprintln(out, "✓ Driver checks passed")
	}
}

func validationMessage(issue validationIssue) string {
	parts := make([]string, 0, 3)
	if issue.File != "" {
		parts = append(parts, issue.File)
		if issue.Line != 0 {
			parts[0] += fmt.Sprintf(":%d", issue.Line)
		}
	}
	parts = append(parts, issue.Message)
	message := strings.Join(parts, ": ")
	if issue.URL != "" {
		message += " (" + issue.URL + ")"
	}
	return message
}
