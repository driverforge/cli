package cli

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/fuzz"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/internal/proxyrules"
	"github.com/driverforge/cli/internal/remote4"
	"github.com/driverforge/cli/internal/ui"
)

type fuzzOptions struct {
	enabled  bool
	seed     int64
	sessions int
	steps    int
	lua      string
}

const maxFuzzSeed = 1<<31 - 2

func (o *fuzzOptions) flags(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&o.enabled, "fuzz", false, "also run seeded random sessions under Harness with injected faults")
	cmd.Flags().Int64Var(&o.seed, "seed", 0, "replay one fuzz session by its seed")
	cmd.Flags().IntVar(&o.sessions, "sessions", 20, "fuzz sessions to run")
	cmd.Flags().IntVar(&o.steps, "steps", 50, "steps in each fuzz session")
	cmd.Flags().StringVar(&o.lua, "lua", "", "Lua 5.1 interpreter with Harness installed (default: DRIVERFORGE_LUA, then lua5.1, luajit, lua)")
}

func (o *fuzzOptions) check(cmd *cobra.Command) error {
	for _, name := range []string{"seed", "sessions", "steps", "lua"} {
		if cmd.Flags().Changed(name) && !o.enabled {
			return clierr.WithCode(clierr.User(fmt.Sprintf("--%s needs --fuzz", name), "add --fuzz"), codeUsage)
		}
	}
	if cmd.Flags().Changed("seed") && (o.seed < 1 || o.seed > maxFuzzSeed) {
		return clierr.WithCode(clierr.User(fmt.Sprintf("--seed must be from 1 to %d", maxFuzzSeed), "use the seed a failed run printed"), codeUsage)
	}
	if o.sessions < 1 || o.sessions > 1000 || o.steps < 1 || o.steps > 10000 {
		return clierr.WithCode(clierr.User("--sessions must be 1 to 1000 and --steps 1 to 10000", ""), codeUsage)
	}
	return nil
}

func (o fuzzOptions) seeds() ([]int64, error) {
	if o.seed != 0 {
		return []int64{o.seed}, nil
	}
	seeds := make([]int64, o.sessions)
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
	Sessions    int           `json:"sessions"`
	Steps       int           `json:"steps"`
	FailedSeeds []int64       `json:"failed_seeds"`
	Trace       *fuzzTraceOut `json:"trace,omitempty"`
}

// fuzzTraceOut is the step list of the first failed session.
type fuzzTraceOut struct {
	Seed  int64    `json:"seed"`
	Steps []string `json:"steps"`
}

// runFuzz runs the sessions and adds their findings to the report. Findings
// repeat across sessions, so each is reported once, with the first seed that
// produced it.
func runFuzz(cmd *cobra.Command, proj project.Project, cfg *driverforgeconfig.Config, o fuzzOptions, rules []proxyrules.Rules, report *validationOut) error {
	lua, err := remote4.FindLua(o.lua)
	if err != nil {
		return clierr.WithCode(clierr.WrapT(err, "Lua not found", "fuzzing runs the driver under Harness with a local Lua 5.1",
			"install Lua 5.1 (brew install lua@5.1) or point --lua at an interpreter"), codeRuntimeUnavailable)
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
	opts := fuzz.Options{
		Lua: lua, Dir: proj.Dir, Seeds: seeds, Steps: o.steps, Rules: rules,
		Driver: rel(filepath.Join(proj.SrcDir, entry)), XML: rel(filepath.Join(proj.SrcDir, "driver.xml")),
	}
	var sessions []fuzz.Session
	work := func(ctx context.Context, p ui.Progress) error {
		var runErr error
		sessions, runErr = fuzz.Run(ctx, opts)
		if runErr == nil && p != nil {
			p.Step(fmt.Sprintf("Fuzzed %d sessions", len(sessions)))
		}
		return runErr
	}
	if ui.Interactive(flagNoTUI) || structured() {
		_, err = runFrame(cmd.Context(), textOut(cmd), ui.FrameOptions{Step: fmt.Sprintf("Fuzzing %d sessions…", len(seeds))}, work)
	} else {
		err = work(cmd.Context(), nil)
	}
	var missing fuzz.ErrHarnessMissing
	if errors.As(err, &missing) {
		return clierr.WithCode(clierr.WrapT(err, "Harness not found", "fuzzing needs Harness installed for "+lua,
			"install it with `luarocks install driverforge/control4-harness` and put it on the path with `eval \"$(luarocks path)\"`"), codeRuntimeUnavailable)
	}
	if err != nil {
		return err
	}
	addFuzzFindings(sessions, o.steps, report)
	return nil
}

func addFuzzFindings(sessions []fuzz.Session, steps int, report *validationOut) {
	summary := &fuzzOut{Sessions: len(sessions), Steps: steps, FailedSeeds: []int64{}}
	seen := map[string]bool{}
	add := func(issue bool, session fuzz.Session, f fuzz.Finding) {
		key := fmt.Sprint(issue, f.Code, f.Proxy, f.Name, f.Callback, f.Message)
		if f.Code == "fuzz_timers_piling" {
			key = f.Code
		}
		if seen[key] {
			return
		}
		seen[key] = true
		entry := validationIssue{Code: f.Code, Name: f.Name, Proxy: f.Proxy, URL: f.URL, Seed: session.Seed,
			Message: fmt.Sprintf("seed %d, step %d: %s", session.Seed, f.Step, f.Message)}
		if issue {
			report.addIssue(entry)
		} else {
			report.Warnings = append(report.Warnings, entry)
		}
	}
	for _, session := range sessions {
		if len(session.Failures) > 0 {
			summary.FailedSeeds = append(summary.FailedSeeds, session.Seed)
			if summary.Trace == nil {
				summary.Trace = &fuzzTraceOut{Seed: session.Seed, Steps: session.Trace}
			}
		}
		for _, f := range session.Failures {
			add(true, session, f)
		}
		for _, f := range session.Warnings {
			add(false, session, f)
		}
	}
	report.Fuzz = summary
}
