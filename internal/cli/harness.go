package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/fuzz"
	"github.com/driverforge/cli/internal/remote4"
	"github.com/driverforge/cli/internal/ui"
)

func newHarnessCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "harness",
		Short: "Manage Harness, the Driverforge test engine for Control4 drivers",
	}
	cmd.AddCommand(newHarnessInstallCmd())
	return cmd
}

type harnessInstallOut struct {
	Lua       string `json:"lua"`
	Source    string `json:"source"`
	Installed bool   `json:"installed"`
}

func newHarnessInstallCmd() *cobra.Command {
	var lua, from string
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install Harness for the local Lua, with LuaRocks",
		Long: `Install Harness, the Driverforge test engine for Control4 drivers, into
your LuaRocks tree (~/.luarocks), built for the Lua 5.1 or LuaJIT that fuzz
uses. It runs
LuaRocks with the paths Harness's native modules need, so you don't have to.

Lua or LuaJIT, LuaRocks and the libraries Harness builds on must be installed
first; when they aren't, it says what to install.

--from builds Harness from a local checkout instead of downloading it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return installHarness(cmd, lua, from)
		},
	}
	cmd.Flags().StringVar(&lua, "lua", "", "Lua 5.1 interpreter to install for (default: DRIVERFORGE_LUA, then lua5.1, luajit, lua)")
	cmd.Flags().StringVar(&from, "from", "", "build from a Harness checkout (the directory with its rockspec)")
	return cmd
}

// prerequisitesMissing reports what has to be installed before Harness can
// be, as setup steps.
func prerequisitesMissing(cmd *cobra.Command, explicit string) error {
	name := filepath.Base(os.Args[0])
	steps := append(fuzzPrerequisiteSteps(explicit), setupStep{"Install Harness", name + " harness install"})
	failure := newCmdErr(codeRuntimeUnavailable, "installing Harness needs Lua and LuaRocks", "install them, then run the command again").
		with("steps", steps)
	if structured() {
		return clierr.AsFatal(failure.asUserError())
	}
	renderSetup(textOut(cmd), "Before installing Harness",
		"Harness needs Lua 5.1 or LuaJIT, LuaRocks and a few libraries. Install them first:", steps)
	return silentExit(failure.exit())
}

func installHarness(cmd *cobra.Command, explicit, from string) error {
	lua, err := remote4.FindLua(explicit)
	luarocks := firstCommand("luarocks-5.1", "luarocks")
	if err != nil || luarocks == "" {
		return prerequisitesMissing(cmd, explicit)
	}
	source, err := runHarnessInstall(cmd, lua, luarocks, from)
	if err != nil {
		return err
	}
	return emit(cmd, harnessInstallOut{Lua: lua, Source: source, Installed: true}, func(w io.Writer) error {
		ui.Fprintln(w, "\nRun `"+filepath.Base(os.Args[0])+" fuzz` to fuzz your driver.")
		return nil
	})
}

// runHarnessInstall installs Harness for lua with LuaRocks, from luarocks.org
// or, with from, a Harness checkout, and returns where it came from.
func runHarnessInstall(cmd *cobra.Command, lua, luarocks, from string) (string, error) {
	args := []string{"--lua-version", "5.1"}
	if runtime.GOOS == "darwin" {
		// Build for the interpreter fuzz will use, wherever it's installed.
		args = append(args, "--lua-dir", filepath.Dir(filepath.Dir(lua)))
	}
	source := "driverforge/control4-harness"
	if from != "" {
		rockspecs, _ := filepath.Glob(filepath.Join(from, "*.rockspec"))
		if len(rockspecs) != 1 {
			return "", clierr.WithCode(clierr.User(from+" isn't a Harness checkout", "pass the directory that holds Harness's rockspec"), codeUsage)
		}
		source = rockspecs[0]
		args = append(args, "make")
	} else {
		args = append(args, "install")
	}
	if os.Geteuid() != 0 {
		args = append(args, "--local")
	}
	if from == "" {
		args = append(args, source)
	} else {
		args = append(args, filepath.Base(source))
	}
	args = append(args, nativeLibraryDirs()...)

	out := textOut(cmd)
	work := func(ctx context.Context, p ui.Progress) error {
		p.Row("lua", lua)
		p.Row("from", source)
		p.Logf("%s %s", luarocks, strings.Join(args, " "))
		run := exec.CommandContext(ctx, luarocks, args...)
		if from != "" {
			run.Dir = from
		}
		var log bytes.Buffer
		run.Stdout, run.Stderr = &log, &log
		if err := run.Run(); err != nil {
			return clierr.WithCode(clierr.WrapT(err, "Harness didn't install", "LuaRocks failed: "+lastLine(log.String()),
				"check that the libraries in the setup steps are installed (`driverforge fuzz` lists them), then run this again"), codeRuntimeUnavailable)
		}
		if !fuzz.HarnessInstalled(ctx, lua) {
			return clierr.WithCode(clierr.User("Harness installed, but "+filepath.Base(lua)+" can't load it",
				"run `driverforge harness install --lua <interpreter>` for the Lua you fuzz with"), codeRuntimeUnavailable)
		}
		p.Step("Harness installed")
		return nil
	}
	var err error
	if ui.Interactive(flagNoTUI) || structured() {
		_, err = runFrame(cmd.Context(), out, ui.FrameOptions{Step: "Installing Harness…", DetailsOpen: flagVerbose}, work)
	} else {
		ui.Fprintln(out, "Installing Harness…")
		err = work(cmd.Context(), linePrinter{out})
	}
	return source, err
}

// nativeLibraryDirs are the LuaRocks variables that point Harness's native
// modules at Homebrew's keg-only libraries, which LuaRocks doesn't search.
func nativeLibraryDirs() []string {
	if runtime.GOOS != "darwin" || !hasCommand("brew") {
		return nil
	}
	var vars []string
	for name, formula := range map[string]string{"ZIP_DIR": "libzip", "EXPAT_DIR": "expat", "OPENSSL_DIR": "openssl@3"} {
		prefix, err := exec.Command("brew", "--prefix", formula).Output()
		if dir := strings.TrimSpace(string(prefix)); err == nil && dir != "" {
			if _, err := os.Stat(dir); err == nil {
				vars = append(vars, name+"="+dir)
			}
		}
	}
	return vars
}

func firstCommand(names ...string) string {
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// linePrinter is a Progress for a plain terminal or a pipe: steps and rows as
// lines, the details log only with --verbose.
type linePrinter struct{ w io.Writer }

func (l linePrinter) Step(label string) { ui.Fprintln(l.w, label) }
func (l linePrinter) Logf(format string, a ...any) {
	if flagVerbose {
		ui.Fprintln(l.w, ui.Muted(fmt.Sprintf(format, a...)))
	}
}
func (l linePrinter) Warnf(format string, a ...any) { ui.Fprintln(l.w, fmt.Sprintf(format, a...)) }
func (l linePrinter) Row(key, val string)           { ui.Fprintln(l.w, "  "+key+"  "+val) }
