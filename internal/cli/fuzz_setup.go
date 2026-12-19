package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/fuzz"
	"github.com/driverforge/cli/internal/remote4"
	"github.com/driverforge/cli/internal/ui"
)

// setupStep is one thing to run to set up fuzzing. Command may span lines,
// continued with a trailing backslash, so each part reads on its own.
type setupStep struct {
	Title   string `json:"title"`
	Command string `json:"command"`
}

// prerequisite is something Harness needs installed before it can be:
// found reports whether it is, and packages names it per package manager.
type prerequisite struct {
	name     string
	found    func(lua string) bool
	packages map[string][]string // "brew", "apk", "apt"
}

var harnessPrerequisites = []prerequisite{
	{"Lua 5.1 or LuaJIT", func(lua string) bool { return lua != "" },
		map[string][]string{"brew": {"luajit"}, "apk": {"lua5.1"}, "apt": {"lua5.1"}}},
	{"Lua headers", luaHeadersFound,
		map[string][]string{"brew": {"luajit"}, "apk": {"lua5.1-dev"}, "apt": {"liblua5.1-0-dev"}}},
	{"LuaRocks", func(string) bool { return firstCommand("luarocks-5.1", "luarocks") != "" },
		map[string][]string{"brew": {"luarocks"}, "apk": {"luarocks5.1"}, "apt": {"luarocks"}}},
	{"a C compiler", func(string) bool { return firstCommand("cc", "gcc", "clang") != "" },
		map[string][]string{"apk": {"build-base"}, "apt": {"build-essential"}}},
	{"unzip", func(string) bool { return hasCommand("unzip") },
		map[string][]string{"apk": {"unzip"}, "apt": {"unzip"}}},
	{"git", func(string) bool { return hasCommand("git") },
		map[string][]string{"apk": {"git"}, "apt": {"git"}}},
	{"libzip", headerFound("libzip", "zip.h"),
		map[string][]string{"brew": {"libzip"}, "apk": {"libzip-dev"}, "apt": {"libzip-dev"}}},
	{"expat", headerFound("expat", "expat.h"),
		map[string][]string{"brew": {"expat"}, "apk": {"expat-dev"}, "apt": {"libexpat1-dev"}}},
	{"OpenSSL", headerFound("openssl@3", "openssl/ssl.h"),
		map[string][]string{"brew": {"openssl@3"}, "apk": {"openssl-dev"}, "apt": {"libssl-dev"}}},
}

// includeDirs are where C headers are installed: the system's, Homebrew's,
// and the keg-only formula's own when one is named.
func includeDirs(formula string) []string {
	dirs := []string{"/usr/include", "/usr/local/include", "/opt/homebrew/include"}
	if formula != "" && runtime.GOOS == "darwin" {
		for _, root := range []string{"/opt/homebrew/opt", "/usr/local/opt"} {
			dirs = append(dirs, filepath.Join(root, formula, "include"))
		}
	}
	return dirs
}

func headerFound(formula, header string) func(string) bool {
	return func(string) bool {
		for _, dir := range includeDirs(formula) {
			if _, err := os.Stat(filepath.Join(dir, header)); err == nil {
				return true
			}
		}
		return false
	}
}

// luaHeadersFound reports whether lua.h is installed beside the interpreter
// or where the system keeps Lua 5.1's.
func luaHeadersFound(lua string) bool {
	if lua == "" {
		return false
	}
	prefix := filepath.Dir(filepath.Dir(lua))
	for _, dir := range []string{
		filepath.Join(prefix, "include"), filepath.Join(prefix, "include", "luajit-2.1"),
		filepath.Join(prefix, "include", "lua5.1"), "/usr/include/lua5.1", "/usr/local/include/luajit-2.1",
	} {
		if _, err := os.Stat(filepath.Join(dir, "lua.h")); err == nil {
			return true
		}
	}
	return false
}

// fuzzPrerequisiteSteps install what Harness needs and this machine lacks:
// Lua 5.1 (or LuaJIT), LuaRocks, a C compiler and the libraries its native
// modules build on. They change the machine's packages, so the person runs
// them. Nothing missing, no steps.
func fuzzPrerequisiteSteps(explicit string) []setupStep {
	lua, _ := remote4.FindLua(explicit)
	var names, brew, apk, apt []string
	add := func(list *[]string, pkgs []string) {
		for _, p := range pkgs {
			if !slices.Contains(*list, p) {
				*list = append(*list, p)
			}
		}
	}
	for _, p := range harnessPrerequisites {
		if p.found(lua) {
			continue
		}
		switch {
		case p.name != "Lua headers":
			names = append(names, p.name)
		case lua != "":
			names = append(names, "the headers for "+filepath.Base(lua))
		}
		add(&brew, p.packages["brew"])
		add(&apk, p.packages["apk"])
		add(&apt, p.packages["apt"])
	}
	if len(names) == 0 {
		return nil
	}
	title := "Install " + joinAnd(names)
	switch {
	case runtime.GOOS == "darwin" && hasCommand("brew"):
		if len(brew) == 0 {
			break
		}
		return []setupStep{{title, "brew install " + strings.Join(brew, " ")}}
	case runtime.GOOS == "linux" && hasCommand("apk"):
		return []setupStep{{title, "apk add " + strings.Join(apk, " ")}}
	case runtime.GOOS == "linux" && hasCommand("apt-get"):
		sudo := "sudo "
		if os.Geteuid() == 0 {
			sudo = ""
		}
		return []setupStep{{title, sudo + "apt-get install -y " + strings.Join(apt, " ")}}
	}
	return []setupStep{{title + ", with your package manager (on Windows, fuzz under WSL)", ""}}
}

func joinAnd(items []string) string {
	if len(items) == 1 {
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// fuzzSetupSteps are everything to run before fuzzing: whatever this machine
// lacks, then Harness, which the CLI installs.
func fuzzSetupSteps(name, explicit string) []setupStep {
	steps := fuzzPrerequisiteSteps(explicit)
	return append(steps, setupStep{"Install Harness", name + " harness install"})
}

func hasCommand(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// checkFuzzRuntime makes sure Lua and Harness are installed before fuzzing
// starts. At a terminal it offers to run the setup steps, one at a time, and
// fuzzing carries on once they're done. Otherwise a person gets the steps to
// run, and structured output a runtime_unavailable error carrying them.
func checkFuzzRuntime(cmd *cobra.Command, explicit, harnessFrom string) error {
	missing, ok := fuzzRuntimeMissing(cmd.Context(), explicit)
	if ok {
		return nil
	}
	name := filepath.Base(os.Args[0])
	prereqs := fuzzPrerequisiteSteps(explicit)
	steps := append(append(prereqs, setupStep{"Install Harness", name + " harness install"}), setupStep{"Fuzz your driver", name + " fuzz"})
	failure := newCmdErr(codeRuntimeUnavailable, "fuzzing needs "+missing+" installed", "run the setup steps, then fuzz again").
		with("steps", steps)
	if structured() {
		return clierr.AsFatal(failure.asUserError())
	}
	out := textOut(cmd)
	if !ui.Interactive(flagNoTUI) {
		renderFuzzSetup(out, missing, steps)
		return silentExit(failure.exit())
	}
	return guideFuzzSetup(cmd, out, explicit, harnessFrom, missing, prereqs, steps, failure.exit())
}

// fuzzRuntimeMissing names what fuzzing lacks, Lua or Harness, if anything.
func fuzzRuntimeMissing(ctx context.Context, explicit string) (string, bool) {
	lua, err := remote4.FindLua(explicit)
	if err != nil {
		return "Lua", false
	}
	if !fuzz.HarnessInstalled(ctx, lua) {
		return "Harness", false
	}
	return "", true
}

// guideFuzzSetup walks a person through the setup steps at their terminal,
// running each command only once they agree. Commands run attached to the
// terminal, so sudo can ask for a password and the output shows as it goes.
func guideFuzzSetup(cmd *cobra.Command, out io.Writer, explicit, harnessFrom, missing string, prereqs, steps []setupStep, exit int) error {
	renderSetup(out, "Set up fuzzing",
		fmt.Sprintf("Fuzzing runs your driver on this machine under Harness, the Driverforge test\nengine for Control4 drivers. %s isn't installed yet. These steps set it up\nonce; each runs only when you say so:", missing), steps)
	stop := func(format string, a ...any) error {
		ui.Fprintln(out, "\n"+fmt.Sprintf(format, a...))
		return silentExit(exit)
	}
	for i, step := range prereqs {
		if step.Command == "" {
			return stop("Step %d needs doing by hand: %s. Then run `%s` again.", i+1, step.Title, steps[len(steps)-1].Command)
		}
		run, err := ui.Confirm(fmt.Sprintf("Run step %d now?", i+1), step.Command, true)
		if err != nil {
			return err
		}
		if !run {
			return stop("Stopped before step %d. Run the steps above yourself, then `%s`.", i+1, steps[len(steps)-1].Command)
		}
		ui.Fprintln(out, "")
		sh := exec.CommandContext(cmd.Context(), "sh", "-c", step.Command)
		sh.Stdin, sh.Stdout, sh.Stderr = os.Stdin, out, cmd.ErrOrStderr()
		if err := sh.Run(); err != nil {
			return stop("Step %d didn't finish (%v). Fix what it reported above, then run `%s` again.", i+1, err, steps[len(steps)-1].Command)
		}
	}
	harnessStep := len(prereqs) + 1
	lua, err := remote4.FindLua(explicit)
	luarocks := firstCommand("luarocks-5.1", "luarocks")
	if err != nil || luarocks == "" {
		return stop("Lua or LuaRocks still isn't on your PATH. Open a new terminal and run `%s` again.", steps[len(steps)-1].Command)
	}
	run, err := ui.Confirm(fmt.Sprintf("Run step %d now?", harnessStep), "Install Harness for "+lua+" into ~/.luarocks", true)
	if err != nil {
		return err
	}
	if !run {
		return stop("Stopped before step %d. Run `%s`, then `%s`.", harnessStep, steps[harnessStep-1].Command, steps[len(steps)-1].Command)
	}
	if _, err := runHarnessInstall(cmd, lua, luarocks, harnessFrom); err != nil {
		return err
	}
	if missing, ok := fuzzRuntimeMissing(cmd.Context(), explicit); !ok {
		return stop("%s still isn't loading. Run `%s` to see the setup steps again.", missing, steps[len(steps)-1].Command)
	}
	ui.Fprintln(out, "\n"+ui.Heading("Fuzzing is set up")+" — fuzzing your driver now.\n")
	return nil
}

func renderFuzzSetup(out io.Writer, missing string, steps []setupStep) {
	renderSetup(out, "Set up fuzzing",
		fmt.Sprintf("Fuzzing runs your driver on this machine under Harness, the Driverforge test\nengine for Control4 drivers. %s isn't installed yet; set it up once:", missing), steps)
}

// renderSetup lists numbered setup steps, each command laid out to copy.
func renderSetup(out io.Writer, heading, intro string, steps []setupStep) {
	var b strings.Builder
	b.WriteString(ui.Heading(heading) + "\n\n" + intro + "\n")
	for i, step := range steps {
		b.WriteString(fmt.Sprintf("\n%d. %s\n", i+1, step.Title))
		if step.Command != "" {
			b.WriteString("\n     " + strings.ReplaceAll(step.Command, "\n", "\n     ") + "\n")
		}
	}
	b.WriteString("\n" + ui.Muted("What fuzzing does: "+checkURL(checkFuzz)))
	ui.Fprintln(out, b.String())
}
