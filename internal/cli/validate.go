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
}

type validationOut struct {
	Valid           bool              `json:"valid"`
	MinimumOS       string            `json:"minimum_os,omitempty"`
	RequiredByCalls string            `json:"required_by_calls,omitempty"`
	DeclaredProxies []string          `json:"declared_proxies"`
	TargetProxies   []string          `json:"target_proxies"`
	Issues          []validationIssue `json:"issues"`
	Warnings        []validationIssue `json:"warnings"`
}

func newValidateCmd() *cobra.Command {
	var manifest string
	var versions bool
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate the driver's proxy declarations and Control4 OS compatibility",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return validateProject(cmd, manifest, false)
		},
	}
	cmd.PersistentFlags().StringVar(&manifest, "c4zproj", "", "path to the driver manifest (auto-detected when omitted)")
	osCmd := &cobra.Command{
		Use:   "os",
		Short: "Check Lua calls against the project's supported Control4 OS",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if versions {
				return c4api.WriteVersions(cmd.OutOrStdout())
			}
			return validateProject(cmd, manifest, true)
		},
	}
	osCmd.Flags().BoolVar(&versions, "api-versions", false, "write the generated DriverWorks API versions as JSON")
	cmd.AddCommand(osCmd)
	return cmd
}

func validateProject(cmd *cobra.Command, manifest string, osOnly bool) error {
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
	if !osOnly {
		if err := validateProxies(proj, cfg.Proxies, &report); err != nil {
			return err
		}
	}
	if err := validateOS(proj, cfg, &report); err != nil {
		return err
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

func validateProxies(proj project.Project, targets []string, report *validationOut) error {
	if err := validateCompatibility(driverforgeconfig.Compatibility{Proxies: targets}); err != nil {
		return clierr.WithCode(clierr.Wrap(err, "invalid project proxies", "check proxies in .driverforge/config.json"), codeInvalidConfig)
	}
	file := filepath.Join(proj.SrcDir, "driver.xml")
	xml, err := os.ReadFile(file)
	if err != nil {
		return clierr.WithCode(clierr.Wrap(err, "couldn't read driver.xml", "check the driver source directory"), codeInvalidConfig)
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
	relative, err := filepath.Rel(proj.Dir, file)
	if err != nil {
		return err
	}
	report.Issues = append(report.Issues, proxyDifferences(filepath.ToSlash(relative), report.TargetProxies, authored.Proxies)...)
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
			issues = append(issues, validationIssue{"proxy_missing", fmt.Sprintf("configured proxy %q is absent from driver.xml", target), file, 0, "", ""})
		}
	}
	for _, proxy := range declared {
		if !slices.Contains(targets, proxy) {
			issues = append(issues, validationIssue{"proxy_unconfigured", fmt.Sprintf("driver.xml declares proxy %q which is absent from project config", proxy), file, 0, "", ""})
		}
	}
	return issues
}

func validationFailure(cmd *cobra.Command, report validationOut) error {
	if !structured() {
		renderValidation(textOut(cmd), report)
	}
	return newCmdErr(codeValidationFailed, "driver compatibility checks failed", "fix the reported files or update the project's compatibility declarations").
		with("validation", report).asUserError()
}

func renderValidation(out io.Writer, report validationOut) {
	for _, issue := range report.Issues {
		fmt.Fprintln(out, "✗ "+validationMessage(issue))
	}
	for _, warning := range report.Warnings {
		fmt.Fprintln(out, "⚠ "+validationMessage(warning))
	}
	if report.Valid {
		fmt.Fprintln(out, "✓ Driver compatibility checks passed")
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
	return strings.Join(parts, ": ")
}
