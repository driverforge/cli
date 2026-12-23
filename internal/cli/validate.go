package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/internal/proxyrules"
	"github.com/driverforge/cli/internal/ui"
	"github.com/driverforge/cli/pkg/c4api"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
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
	// Calls are the DriverWorks calls a summary covers (os_version_unknown).
	Calls []string `json:"calls,omitempty"`
	// Seed replays the fuzz run that found the issue.
	Seed int64 `json:"seed,omitempty"`
	// OtherSeeds are the later fuzz runs that found it too.
	OtherSeeds []int64 `json:"other_seeds,omitempty"`
	// check is the check that raised it, to group the text output.
	check string
	// finding is a fuzz finding without its seed, for the text output,
	// which lists findings under their run.
	finding string
}

type validationOut struct {
	Valid           bool   `json:"valid"`
	MinimumOS       string `json:"minimum_os,omitempty"`
	RequiredByCalls string `json:"required_by_calls,omitempty"`
	// SDKMinimumOS is the OS the embedded Driverforge SDK needs, when it is
	// newer than MinimumOS.
	SDKMinimumOS string `json:"sdk_minimum_os,omitempty"`
	// DeclaredProxies are the proxies in driver.xml's <proxies>.
	DeclaredProxies []string          `json:"declared_proxies"`
	Issues          []validationIssue `json:"issues"`
	Warnings        []validationIssue `json:"warnings"`
	// ProxyRules is how much of each proxy's documented commands the driver
	// handles, when Anvil's proxy rules were available.
	ProxyRules []proxyrules.Coverage `json:"proxy_rules,omitempty"`
	Fuzz       *fuzzOut              `json:"fuzz,omitempty"`

	// checks is what this run was asked to check, for the text summary.
	checks validationChecks
	// failed counts each check's issues, for the text summary.
	failed map[string]int
}

// tally attributes the issues a check added to it.
func (r *validationOut) tally(check string, before int) {
	if n := len(r.Issues) - before; n > 0 {
		if r.failed == nil {
			r.failed = map[string]int{}
		}
		r.failed[check] += n
	}
}

// addIssue records an issue once: checks that share parsed Lua each report a
// file that fails to parse.
func (r *validationOut) addIssue(issue validationIssue) {
	same := func(other validationIssue) bool {
		if issue.Code == "lua_parse_error" {
			// Each check's parser words the error differently.
			return other.Code == issue.Code && other.File == issue.File
		}
		return reflect.DeepEqual(other, issue)
	}
	if !slices.ContainsFunc(r.Issues, same) {
		r.Issues = append(r.Issues, issue)
	}
}

// validationChecks selects which checks a validate run performs.
type validationChecks struct {
	proxies, os, xml, names bool
	fuzz                    *fuzzOptions
	warningsAsErrors        bool
}

func newAPIVersionsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "api-versions",
		Short: "Print the DriverWorks API versions the OS check uses, as JSON",
		Long: `Print the OS version each DriverWorks call was introduced in, as the build's
OS compatibility check and Harness use them. versions maps calls such as
C4:SendToProxy to an OS version; no_stated_version lists documented calls
whose pages give no version.

The table comes from the Control4 definitions the project pins in
.driverforge/config.json, or the latest outside a project.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var cfg *driverforgeconfig.Config
			if proj, err := project.Locate(flagProjectDir); err == nil {
				if cfg, err = driverforgeconfig.Load(proj.Dir); err != nil {
					return err
				}
			}
			loaded, err := newRunDefinitions(cfg).get(cmd.Context())
			if err != nil {
				reason, expected := definitionsUnavailable(err)
				if !expected {
					return err
				}
				return clierr.WithCode(clierr.UserT("Control4 definitions unavailable", capitalise(reason), ""), codeDefinitionsUnavailable)
			}
			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			return encoder.Encode(loaded.API)
		},
	}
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
	var report validationOut
	ran := false // every check ran, so there are results to show
	work := func(ctx context.Context, p ui.Progress) error {
		var err error
		report, err = runValidation(ctx, proj, cfg, checks, p)
		if err != nil {
			return err
		}
		ran = true
		p.Step(validationHeadline(report))
		if failsValidation(report, checks) {
			return validationErr(report)
		}
		return nil
	}

	// Like build: a live frame for a person (a step per check, a row per
	// result, details behind tab) and progress lines under structured output.
	if ui.Interactive(flagNoTUI) || structured() {
		// Fuzz prints its whole outcome after the frame, so its frame clears.
		opts := ui.FrameOptions{Step: "Checking the driver…", DetailsOpen: flagVerbose, CollapseOnFailure: true,
			Ephemeral: checks.fuzz != nil}
		if _, err := runFrame(cmd.Context(), textOut(cmd), opts, work); err != nil {
			if ran && !structured() {
				renderValidationResults(textOut(cmd), report)
			}
			return err
		}
		return emit(cmd, report, func(out io.Writer) error {
			renderValidationResults(out, report)
			return nil
		})
	}
	// In a pipe, the same result with a card in place of the frame.
	report, err = runValidation(cmd.Context(), proj, cfg, checks, nopProgress{})
	if err != nil {
		return err
	}
	if failsValidation(report, checks) {
		renderValidation(textOut(cmd), report)
		return validationErr(report)
	}
	return emit(cmd, report, func(out io.Writer) error {
		renderValidation(out, report)
		return nil
	})
}

// failsValidation reports whether a run fails: on any error, and with
// --warnings-as-errors on any finding warning.
func failsValidation(report validationOut, checks validationChecks) bool {
	return !report.Valid || checks.warningsAsErrors && len(findingWarnings(report)) > 0
}

// runValidation runs the requested checks in turn, reporting each one's start
// and result through p.
func runValidation(ctx context.Context, proj project.Project, cfg *driverforgeconfig.Config, checks validationChecks, p ui.Progress) (validationOut, error) {
	v := &validationRun{
		ctx: ctx, proj: proj, cfg: cfg, p: p, defs: newRunDefinitions(cfg),
		report: validationOut{Issues: []validationIssue{}, Warnings: []validationIssue{}, checks: checks},
	}
	steps := []struct {
		on  bool
		run func() error
	}{
		{checks.proxies, v.proxies},
		{checks.os, v.os},
		{checks.xml, v.xml},
		{checks.names, v.names},
		{checks.fuzz != nil, v.fuzz},
	}
	for _, step := range steps {
		if !step.on {
			continue
		}
		if err := step.run(); err != nil {
			return v.report, err
		}
	}
	v.report.Valid = len(v.report.Issues) == 0
	return v.report, nil
}

// validationRun is one run of the checks: what they share, such as the
// driver's Lua, loaded once, and the proxy rules fuzzing reuses.
type validationRun struct {
	ctx     context.Context
	proj    project.Project
	cfg     *driverforgeconfig.Config
	p       ui.Progress
	defs    *runDefinitions
	report  validationOut
	program *luaProgram
	rules   []proxyrules.Rules
	// capabilities are the ones driver.xml declares, which decide the
	// commands the driver must handle and fuzzing sends.
	capabilities map[string]proxyrules.Capability
}

func (v *validationRun) lua() (*luaProgram, error) {
	if v.program != nil {
		return v.program, nil
	}
	var err error
	v.program, err = loadLuaProgram(v.proj, v.cfg)
	return v.program, err
}

func (v *validationRun) proxies() error {
	check := v.report.start(v.p, checkProxies, "Checking proxies…")
	if err := validateProxies(v.proj, &v.report); err != nil {
		return err
	}
	detail := "driver.xml declares none"
	if len(v.report.DeclaredProxies) > 0 {
		program, err := v.lua()
		if err != nil {
			return err
		}
		v.capabilities, err = declaredCapabilities(v.proj)
		if err != nil {
			return err
		}
		v.rules, err = validateProxyRules(v.ctx, v.defs, v.cfg, program, v.capabilities, &v.report)
		if err != nil {
			return err
		}
		detail = declaredProxiesDetail(v.report)
	}
	check.finish(detail)
	return nil
}

func (v *validationRun) os() error {
	check := v.report.start(v.p, checkOS, "Checking OS compatibility…")
	// Without the definitions the calls can't be checked, but the minimum OS
	// is still read and reported.
	var versions *c4api.VersionTable
	if loaded, err := v.defs.get(v.ctx); err == nil {
		versions = &loaded.API
	}
	if err := validateOS(v.proj, v.cfg, versions, &v.report); err != nil {
		return err
	}
	if versions == nil && v.report.MinimumOS != "" {
		v.report.Warnings = append(v.report.Warnings, v.defs.skipped("api_versions_unavailable", "DriverWorks calls weren't checked against the minimum OS"))
	}
	detail := ""
	if v.report.MinimumOS != "" {
		detail = fmt.Sprintf("OS %s and later", v.report.MinimumOS)
	}
	check.finish(detail)
	return nil
}

func (v *validationRun) xml() error {
	program, err := v.lua()
	if err != nil {
		return err
	}
	check := v.report.start(v.p, checkXML, "Checking driver.xml…")
	xmlFile, xml, err := readDriverXML(v.proj)
	if err != nil {
		return err
	}
	if err := validateXML(xmlFile, xml, program, &v.report); err != nil {
		return err
	}
	check.finish("")
	return nil
}

func (v *validationRun) names() error {
	program, err := v.lua()
	if err != nil {
		return err
	}
	check := v.report.start(v.p, checkNames, "Checking names…")
	validateNames(program, &v.report)
	check.finish("")
	return nil
}

func (v *validationRun) fuzz() error {
	if !v.report.checks.proxies {
		// Fuzzing sends the commands the proxies' rules document.
		if err := validateProxies(v.proj, &v.report); err != nil {
			return err
		}
		v.rules = loadProxyRules(v.ctx, v.defs, &v.report)
	}
	check := v.report.start(v.p, checkFuzz, "Fuzzing the driver…")
	if err := runFuzz(v.ctx, v.proj, v.cfg, *v.report.checks.fuzz, proxyrules.Reachable(v.rules, v.capabilities), v.p, &v.report); err != nil {
		return err
	}
	check.finish(fuzzDetail(v.report.Fuzz))
	return nil
}

// runningCheck is one check in progress: where its issues and warnings start
// in the report, so finish can tell what it found.
type runningCheck struct {
	p                ui.Progress
	report           *validationOut
	name             string
	issues, warnings int
}

func (r *validationOut) start(p ui.Progress, name, step string) runningCheck {
	p.Step(step)
	return runningCheck{p: p, report: r, name: name, issues: len(r.Issues), warnings: len(r.Warnings)}
}

// finish records the check's outcome: a frame row, a status line in the
// details log, and a skip as a warning, which turns the frame amber. Its
// problems and advisories are reported after the frame, so each is tagged
// with the check.
func (c runningCheck) finish(detail string) {
	c.report.tally(c.name, c.issues)
	for i := c.issues; i < len(c.report.Issues); i++ {
		c.report.Issues[i].check = c.name
	}
	for i := c.warnings; i < len(c.report.Warnings); i++ {
		c.report.Warnings[i].check = c.name
	}
	status := func(word string) string {
		return fmt.Sprintf("%-*s  [%s]", len(checkOS), c.name, word)
	}
	for _, warning := range c.report.Warnings[c.warnings:] {
		if skip, ok := skippedChecks[warning.Code]; ok {
			c.p.Row(checkLink(c.name), "– skipped · "+skip.reason)
			c.p.Warnf("%s", status("SKIP"))
			return
		}
	}
	issues := len(c.report.Issues) - c.issues
	switch {
	case issues > 0:
		c.p.Row(checkLink(c.name), "✗ "+failedDetail(*c.report, c.name, issues))
		c.p.Logf("%s", status("FAIL"))
	case detail != "":
		c.p.Row(checkLink(c.name), "✓ passed · "+detail)
		c.p.Logf("%s", status("PASS"))
	default:
		c.p.Row(checkLink(c.name), "✓ passed")
		c.p.Logf("%s", status("PASS"))
	}
}

// nopProgress discards progress, for a run without a frame.
type nopProgress struct{}

func (nopProgress) Step(string)          {}
func (nopProgress) Logf(string, ...any)  {}
func (nopProgress) Warnf(string, ...any) {}
func (nopProgress) Row(string, string)   {}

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

// declaredCapabilities reads the capabilities driver.xml declares, by
// lower-case name, with where each is declared.
func declaredCapabilities(proj project.Project) (map[string]proxyrules.Capability, error) {
	xmlFile, xml, err := readDriverXML(proj)
	if err != nil {
		return nil, err
	}
	caps, err := driverxml.ReadCapabilities(xml)
	if err != nil {
		return nil, clierr.WithCode(clierr.Wrap(err, "invalid driver.xml", "check the XML syntax"), codeInvalidConfig)
	}
	declared := make(map[string]proxyrules.Capability, len(caps))
	for _, c := range caps {
		declared[strings.ToLower(c.Name)] = proxyrules.Capability{Value: c.Value, File: xmlFile, Line: c.Line, Children: c.Children}
	}
	return declared, nil
}

// validateProxies reads the proxies driver.xml declares, which the proxy
// rules are then checked against.
func validateProxies(proj project.Project, report *validationOut) error {
	_, xml, err := readDriverXML(proj)
	if err != nil {
		return err
	}
	authored, err := readAuthoredCompatibility(xml)
	if err != nil {
		return err
	}
	report.DeclaredProxies = authored.Proxies
	return nil
}

func validationErr(report validationOut) error {
	failure := newCmdErr(codeValidationFailed, "Driver checks failed", "").with("validation", report)
	if !structured() {
		// The red frame or card has said so already; only the status is left.
		return silentExit(failure.exit())
	}
	return failure.asUserError()
}

// The checks a validate run reports on, by their names in the text output.
const (
	checkProxies = "proxies"
	checkOS      = "OS compatibility"
	checkXML     = "driver.xml"
	checkNames   = "names"
	checkFuzz    = "fuzz"
)

// skippedChecks are the warnings that mean a check could not run: the check,
// why, and what to declare so it runs.
var skippedChecks = map[string]struct{ check, reason, enable string }{
	"proxy_rules_unavailable": {
		check:  checkProxies,
		reason: "proxy rules unavailable",
	},
	"api_versions_unavailable": {
		check:  checkOS,
		reason: "DriverWorks API versions unavailable",
	},
	"supported_os_undeclared": {
		check:  checkOS,
		reason: "no minimum Control4 OS declared",
		enable: "To check DriverWorks calls against the oldest Control4 OS the driver runs on, set " +
			"<minimum_os_version>3.3.0</minimum_os_version> in driver.xml.",
	},
}

// checksDocs is the driver checks page, with a section explaining each
// check. Published: like a command's slug, it is minted in the link
// shortener and never retired.
const checksDocs = docsBaseURL + "/" + commandSlugPrefix + "checks"

// checkAnchors are each check's section on checksDocs. Published: the CLI
// links to them, so the docs keep these anchors.
var checkAnchors = map[string]string{
	checkProxies: "proxies",
	checkOS:      "os-compatibility",
	checkXML:     "driverxml",
	checkNames:   "names",
}
