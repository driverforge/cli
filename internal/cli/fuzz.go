package cli

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/fuzz"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/internal/proxyrules"
	"github.com/driverforge/cli/internal/remote4"
	"github.com/driverforge/cli/internal/ui"
	"github.com/driverforge/cli/pkg/c4z/manifest"
)

type fuzzOptions struct {
	seed        int64
	runs        int
	steps       int
	lua         string
	harnessFrom string // guided setup builds Harness from this checkout
}

const maxFuzzSeed = 1<<31 - 2

func newFuzzCmd() *cobra.Command {
	var (
		manifest         string
		warningsAsErrors bool
		o                fuzzOptions
	)
	cmd := &cobra.Command{
		Use:   "fuzz",
		Short: "Fuzz the driver: seeded random runs with injected faults",
		Long: `Fuzz runs the driver many times under Harness, the Driverforge test
engine for Control4 drivers, with a local Lua 5.1 or LuaJIT. Each run sends
the commands its proxies document, with random parameters, moves the clock,
and breaks the driver's traffic:
HTTP replies dropped, delayed, garbled or failed, and connections refused,
reset or sent garbage. It reports errors that escape a callback, timers that
pile up, commands that get no answer and notifications that break the
proxy's spec.

Each run is seeded, so --seed replays a failure exactly.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := o.check(cmd); err != nil {
				return err
			}
			if err := checkFuzzRuntime(cmd, o.lua, o.harnessFrom); err != nil {
				return err
			}
			return validateProject(cmd, manifest, validationChecks{fuzz: &o, warningsAsErrors: warningsAsErrors})
		},
	}
	o.flags(cmd)
	cmd.Flags().StringVar(&manifest, "c4zproj", "", "path to the driver manifest (auto-detected when omitted)")
	cmd.Flags().BoolVar(&warningsAsErrors, "warnings-as-errors", false, "fail on warnings too, such as commands that got no answer")
	cmd.Flags().StringVar(&o.harnessFrom, "harness-from", "", "build Harness from this checkout if setup installs it")
	_ = cmd.Flags().MarkHidden("harness-from")
	return cmd
}

func (o *fuzzOptions) flags(cmd *cobra.Command) {
	cmd.Flags().Int64Var(&o.seed, "seed", 0, "replay one fuzz run by its seed")
	cmd.Flags().IntVar(&o.runs, "runs", 20, "how many fuzz runs to make")
	cmd.Flags().IntVar(&o.steps, "steps", 50, "steps in each fuzz run")
	cmd.Flags().StringVar(&o.lua, "lua", "", "Lua 5.1 interpreter with Harness installed (default: DRIVERFORGE_LUA, then lua5.1, luajit, lua)")
}

func (o *fuzzOptions) check(cmd *cobra.Command) error {
	if cmd.Flags().Changed("seed") && (o.seed < 1 || o.seed > maxFuzzSeed) {
		return clierr.WithCode(clierr.User(fmt.Sprintf("--seed must be from 1 to %d", maxFuzzSeed), "use the seed a failed run printed"), codeUsage)
	}
	if o.runs < 1 || o.runs > 1000 || o.steps < 1 || o.steps > 10000 {
		return clierr.WithCode(clierr.User("--runs must be 1 to 1000 and --steps 1 to 10000", ""), codeUsage)
	}
	return nil
}

func (o fuzzOptions) seeds() ([]int64, error) {
	if o.seed != 0 {
		return []int64{o.seed}, nil
	}
	seeds := make([]int64, o.runs)
	var buf [8]byte
	for i := range seeds {
		if _, err := rand.Read(buf[:]); err != nil {
			return nil, err
		}
		seeds[i] = int64(binary.BigEndian.Uint64(buf[:])%maxFuzzSeed) + 1
	}
	return seeds, nil
}

type fuzzOut struct {
	Runs        int              `json:"runs"`
	Steps       int              `json:"steps"`
	FailedSeeds []int64          `json:"failed_seeds"`
	Trace       *fuzzTraceOut    `json:"trace,omitempty"`
	Coverage    *fuzzCoverageOut `json:"coverage"`
}

// fuzzCoverageOut is what the runs did between them, so fuzzing that sent
// nothing can't pass for fuzzing that tested everything.
type fuzzCoverageOut struct {
	// Started is how many runs got the driver past loading.
	Started            int      `json:"started"`
	CommandsSent       int      `json:"commands_sent"`
	CommandsCovered    []string `json:"commands_covered"`
	CommandsDocumented int      `json:"commands_documented"`
	HTTPFaults         int      `json:"http_faults"`
	ConnectionFaults   int      `json:"connection_faults"`
	ClockMoves         int      `json:"clock_moves"`
	// Programming is how many times driver.xml's actions, commands,
	// properties and conditionals were exercised, and which ones.
	ProgrammingExercised int      `json:"programming_exercised"`
	ProgrammingCovered   []string `json:"programming_covered"`
	// NoCommands says why no proxy command was sent, when none was.
	NoCommands string `json:"no_commands,omitempty"`
}

func fuzzCoverage(runs []fuzz.Result, rules []proxyrules.Rules, report *validationOut) *fuzzCoverageOut {
	c := &fuzzCoverageOut{CommandsCovered: []string{}, ProgrammingCovered: []string{}}
	covered, programmed := map[string]bool{}, map[string]bool{}
	for _, s := range runs {
		if s.Stats.Started {
			c.Started++
		}
		c.CommandsSent += len(s.Stats.Commands)
		for _, name := range s.Stats.Commands {
			if !covered[name] {
				covered[name] = true
				c.CommandsCovered = append(c.CommandsCovered, name)
			}
		}
		c.HTTPFaults += s.Stats.HTTP
		c.ConnectionFaults += s.Stats.Connections
		c.ClockMoves += s.Stats.Clock
		c.ProgrammingExercised += len(s.Stats.Programming)
		for _, entry := range s.Stats.Programming {
			if !programmed[entry] {
				programmed[entry] = true
				c.ProgrammingCovered = append(c.ProgrammingCovered, entry)
			}
		}
	}
	slices.Sort(c.CommandsCovered)
	slices.Sort(c.ProgrammingCovered)
	documented := map[string]bool{}
	for _, r := range rules {
		for _, command := range r.Commands {
			documented[command.Name] = true
		}
	}
	c.CommandsDocumented = len(documented)
	if c.CommandsSent > 0 {
		return c
	}
	switch {
	case c.Started == 0:
		c.NoCommands = "the driver never got past loading"
	case len(report.DeclaredProxies) == 0:
		c.NoCommands = "driver.xml declares no proxy"
	case len(rules) == 0 && slices.ContainsFunc(report.Warnings, func(w validationIssue) bool { return w.Code == "proxy_rules_unavailable" }):
		c.NoCommands = "the proxy rules weren't available"
	case len(rules) == 0:
		c.NoCommands = "Driverforge has no rules for " + strings.Join(report.DeclaredProxies, ", ") + " yet"
	case c.CommandsDocumented == 0:
		c.NoCommands = "the proxy rules document no commands"
	}
	return c
}

// fuzzDetail is the fuzz row's summary.
func fuzzDetail(f *fuzzOut) string {
	detail := count(f.Runs, "run") + fmt.Sprintf(" of %d steps", f.Steps)
	if c := f.Coverage; c != nil {
		if c.CommandsSent > 0 {
			detail += fmt.Sprintf(" · %s (%d of %d)", count(c.CommandsSent, "command"), len(c.CommandsCovered), c.CommandsDocumented)
		} else {
			detail += " · no proxy commands sent"
		}
	}
	return detail
}

// fuzzCoverageLines say what the runs did, in plain words.
func fuzzCoverageLines(f *fuzzOut) []string {
	c := f.Coverage
	if c == nil {
		return nil
	}
	if c.Started == 0 {
		return []string{"The driver never got past loading, so nothing else was tested."}
	}
	var lines []string
	if c.Started < f.Runs {
		lines = append(lines, fmt.Sprintf("%d of %d runs got the driver past loading.", c.Started, f.Runs))
	}
	if c.CommandsSent > 0 {
		lines = append(lines, fmt.Sprintf("Sent %s, covering %d of the %d commands the proxy rules document.", count(c.CommandsSent, "proxy command"), len(c.CommandsCovered), c.CommandsDocumented))
	} else {
		line := "Sent no proxy commands: " + c.NoCommands + "."
		if c.ProgrammingExercised == 0 {
			line += " Only start-up, time passing and the driver's own traffic were tested."
		}
		lines = append(lines, line)
	}
	if c.ProgrammingExercised > 0 {
		lines = append(lines, fmt.Sprintf("Ran driver.xml's actions, commands, properties and conditionals %s, reaching %d of them.", count(c.ProgrammingExercised, "time"), len(c.ProgrammingCovered)))
	}
	lines = append(lines, fmt.Sprintf("Broke %s and %s, and moved the clock %s.",
		count(c.HTTPFaults, "web request"), count(c.ConnectionFaults, "connection"), count(c.ClockMoves, "time")))
	return lines
}

// fuzzTraceOut is every step of a run made on its own: a replay with
// --seed, or --runs 1.
type fuzzTraceOut struct {
	Seed  int64    `json:"seed"`
	Steps []string `json:"steps"`
}

// runFuzz makes the runs and adds their findings to the report. Findings
// repeat across runs, so each is reported once, with the first seed that
// produced it.
func runFuzz(ctx context.Context, proj project.Project, cfg *driverforgeconfig.Config, o fuzzOptions, rules []proxyrules.Rules, p ui.Progress, report *validationOut) error {
	lua, err := remote4.FindLua(o.lua)
	if err != nil {
		return clierr.WithCode(clierr.WrapT(err, "Lua not found", "fuzzing runs the driver under Harness with a local Lua 5.1 or LuaJIT",
			"run `driverforge fuzz` for the setup steps"), codeRuntimeUnavailable)
	}
	seeds, err := o.seeds()
	if err != nil {
		return err
	}
	entry := cfg.Entry
	if entry == "" {
		entry = "driver.lua"
	}
	rel := func(path string) string {
		r, err := filepath.Rel(proj.Dir, path)
		if err != nil {
			return path
		}
		return filepath.ToSlash(r)
	}
	fileName := ""
	if man, err := manifest.Parse(proj.ManifestPath); err == nil {
		fileName = man.Name + ".c4z"
	}
	opts := fuzz.Options{
		Lua: lua, Dir: proj.Dir, Seeds: seeds, Steps: o.steps, Rules: rules, FileName: fileName,
		Driver: rel(filepath.Join(proj.SrcDir, entry)), XML: rel(filepath.Join(proj.SrcDir, "driver.xml")),
	}
	p.Step(fmt.Sprintf("Fuzzing %d runs…", len(seeds)))
	runs, err := fuzz.Run(ctx, opts)
	var missing fuzz.ErrHarnessMissing
	if errors.As(err, &missing) {
		return clierr.WithCode(clierr.WrapT(err, "Harness not found", "fuzzing needs Harness installed for "+lua,
			"run `driverforge fuzz` for the setup steps"), codeRuntimeUnavailable)
	}
	if err != nil {
		return err
	}
	recordFuzzHint(proj.SrcDir, "fuzzed")
	addFuzzFindings(runs, o.steps, rules, report)
	return nil
}

func addFuzzFindings(runs []fuzz.Result, steps int, rules []proxyrules.Rules, report *validationOut) {
	summary := &fuzzOut{Runs: len(runs), Steps: steps, FailedSeeds: []int64{}}
	summary.Coverage = fuzzCoverage(runs, rules, report)
	// A finding is listed once, under the first run that found it;
	// later runs that found it are counted on it.
	type place struct {
		issue bool
		at    int
	}
	seen := map[string]place{}
	add := func(issue bool, run fuzz.Result, f fuzz.Finding) {
		key := fmt.Sprint(issue, f.Code, f.Proxy, f.Name, f.Callback, f.Message)
		if f.Code == "fuzz_timers_piling" {
			key = f.Code
		}
		if at, ok := seen[key]; ok {
			list := report.Warnings
			if at.issue {
				list = report.Issues
			}
			if e := &list[at.at]; e.Seed != run.Seed && !slices.Contains(e.OtherSeeds, run.Seed) {
				e.OtherSeeds = append(e.OtherSeeds, run.Seed)
			}
			return
		}
		entry := validationIssue{Code: f.Code, Name: f.Name, Proxy: f.Proxy, URL: f.URL, Seed: run.Seed,
			Message: fmt.Sprintf("seed %d, step %d: %s", run.Seed, f.Step, f.Message),
			finding: fmt.Sprintf("step %d: %s", f.Step, f.Message)}
		if issue {
			seen[key] = place{true, len(report.Issues)}
			report.addIssue(entry)
		} else {
			seen[key] = place{false, len(report.Warnings)}
			report.Warnings = append(report.Warnings, entry)
		}
	}
	for _, run := range runs {
		if len(run.Failures) > 0 {
			summary.FailedSeeds = append(summary.FailedSeeds, run.Seed)
		}
		if len(runs) == 1 && len(run.Trace) > 0 {
			summary.Trace = &fuzzTraceOut{Seed: run.Seed, Steps: run.Trace}
		}
		for _, f := range run.Failures {
			add(true, run, f)
		}
		for _, f := range run.Warnings {
			add(false, run, f)
		}
	}
	report.Fuzz = summary
}
