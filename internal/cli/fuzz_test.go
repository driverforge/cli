package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/driverforge/cli/internal/fuzz"
	"github.com/driverforge/cli/internal/proxyrules"
)

func TestFuzzFindingsAreReportedOnceWithTheirSeed(t *testing.T) {
	errorFinding := fuzz.Finding{Code: "fuzz_driver_error", Message: "ReceivedAsync raised: boom", Step: 4, Callback: "ReceivedAsync"}
	unanswered := fuzz.Finding{Code: "fuzz_command_unanswered", Message: "lock LOCK got nothing", Step: 51, Proxy: "lock", Name: "LOCK"}
	runs := []fuzz.Result{
		{Seed: 11, Failures: []fuzz.Finding{errorFinding, {Code: "fuzz_timers_piling", Message: "22 timers", Step: 51}}, Warnings: []fuzz.Finding{unanswered}, Trace: []string{"1: command lock LOCK"}},
		{Seed: 12, Failures: []fuzz.Finding{errorFinding, {Code: "fuzz_timers_piling", Message: "30 timers", Step: 51}}, Warnings: []fuzz.Finding{unanswered}},
		{Seed: 13},
	}
	report := validationOut{Issues: []validationIssue{}, Warnings: []validationIssue{}}
	addFuzzFindings(runs, 50, nil, &report)
	if len(report.Issues) != 2 || len(report.Warnings) != 1 {
		t.Fatalf("issues %v, warnings %v", report.Issues, report.Warnings)
	}
	if report.Issues[0].Seed != 11 || !strings.HasPrefix(report.Issues[0].Message, "seed 11, step 4: ") {
		t.Errorf("issue = %+v", report.Issues[0])
	}
	// Several runs: the findings name their seed, and the steps are
	// left to a replay of one.
	if f := report.Fuzz; f.Runs != 3 || len(f.FailedSeeds) != 2 || f.Trace != nil {
		t.Errorf("summary = %+v", f)
	}
}

func TestFuzzRejectsABadSeed(t *testing.T) {
	dir := writeBuildableProject(t)
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	out, code := runCompatibilityCommand(t, dir, "fuzz", "--seed", "0")
	if code == 0 || !strings.Contains(out, "--seed must be from 1") {
		t.Fatalf("exited %d: %s", code, out)
	}
}

func TestFuzzNamesTheMissingRuntime(t *testing.T) {
	dir := writeBuildableProject(t)
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	out, code := runCompatibilityCommand(t, dir, "fuzz", "--lua", filepath.Join(dir, "no-such-lua"))
	if code == 0 || !strings.Contains(out, `"runtime_unavailable"`) {
		t.Fatalf("exited %d: %s", code, out)
	}
}

// Without Lua or Harness, a person gets numbered setup steps, not a failure.
func TestFuzzShowsSetupStepsWhenTheRuntimeIsMissing(t *testing.T) {
	dir := writeBuildableProject(t)
	out, code := runCompatibilityCommand(t, dir, "fuzz", "--no-tui", "--lua", filepath.Join(dir, "no-such-lua"))
	if code == 0 {
		t.Fatalf("exited 0: %s", out)
	}
	for _, want := range []string{"Set up fuzzing", "Lua isn't installed yet", "1. ", "2. Install Harness", "3. Fuzz your driver"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "✗") || strings.Contains(out, "error") {
		t.Errorf("setup reads as a failure:\n%s", out)
	}
}

func TestFuzzCoverageSaysWhatTheRunsDid(t *testing.T) {
	rules := []proxyrules.Rules{{Proxy: "light_v2", Commands: []proxyrules.Message{{Name: "ON"}, {Name: "OFF"}, {Name: "SET_LEVEL"}}}}
	runs := []fuzz.Result{
		{Seed: 1, Stats: fuzz.Stats{Started: true, Commands: []string{"ON", "ON", "OFF"}, HTTP: 4, Connections: 1, Clock: 6}},
		{Seed: 2, Stats: fuzz.Stats{Started: true, Commands: []string{"ON"}, HTTP: 2, Clock: 3}},
	}
	report := validationOut{Issues: []validationIssue{}, Warnings: []validationIssue{}, DeclaredProxies: []string{"light_v2"}}
	addFuzzFindings(runs, 50, rules, &report)
	got := *report.Fuzz.Coverage
	got.ProgrammingExercised, got.ProgrammingCovered = 0, nil // covered by the programming tests
	want := fuzzCoverageOut{
		Started: 2, CommandsSent: 4, CommandsCovered: []string{"OFF", "ON"}, CommandsDocumented: 3,
		HTTPFaults: 6, ConnectionFaults: 1, ClockMoves: 9,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("coverage = %+v, want %+v", got, want)
	}
	if got := fuzzDetail(report.Fuzz); got != "2 runs of 50 steps · 4 commands (2 of 3)" {
		t.Errorf("detail = %q", got)
	}
	var out bytes.Buffer
	renderValidationResults(&out, report)
	if !strings.Contains(out.String(), "Sent 4 proxy commands, covering 2 of the 3 commands the proxy rules document.") {
		t.Errorf("output:\n%s", out.String())
	}
}

// A run that sent nothing says so, and why, instead of passing for one that
// tested everything.
func TestFuzzCoverageExplainsNoCommands(t *testing.T) {
	started := []fuzz.Result{{Seed: 1, Stats: fuzz.Stats{Started: true, HTTP: 1}}}
	for _, tc := range []struct {
		name   string
		runs   []fuzz.Result
		report validationOut
		rules  []proxyrules.Rules
		want   string
	}{
		{"never loaded", []fuzz.Result{{Seed: 1}}, validationOut{}, nil, "the driver never got past loading"},
		{"no proxy", started, validationOut{}, nil, "driver.xml declares no proxy"},
		{"signed out", started, validationOut{DeclaredProxies: []string{"lock"}, Warnings: []validationIssue{{Code: "proxy_rules_unavailable"}}}, nil, "the proxy rules weren't available"},
		{"no rules yet", started, validationOut{DeclaredProxies: []string{"media_service"}}, nil, "Driverforge has no rules for media_service yet"},
	} {
		report := tc.report
		addFuzzFindings(tc.runs, 50, tc.rules, &report)
		if got := report.Fuzz.Coverage.NoCommands; got != tc.want {
			t.Errorf("%s: no_commands = %q, want %q", tc.name, got, tc.want)
		}
		if detail := fuzzDetail(report.Fuzz); !strings.HasSuffix(detail, "no proxy commands sent") {
			t.Errorf("%s: detail = %q", tc.name, detail)
		}
	}
}

func TestFuzzTextTellsTheReplayThenTheFindings(t *testing.T) {
	runs := []fuzz.Result{{Seed: 7, Stats: fuzz.Stats{Started: true},
		Failures: []fuzz.Finding{{Code: "fuzz_timers_piling", Message: "22 timers", Step: 51}},
		Trace:    []string{"3: answered GET https://x with garbage", "4: ✗ ReceivedAsync raised: boom"}}}
	report := validationOut{Issues: []validationIssue{}, Warnings: []validationIssue{}}
	addFuzzFindings(runs, 50, nil, &report)
	for i := range report.Issues {
		report.Issues[i].check = checkFuzz
	}
	var out bytes.Buffer
	renderValidationResults(&out, report)
	flat := strings.Join(strings.Fields(out.String()), " ")
	// The run's story comes first and the findings last, so the
	// findings are what is on screen when the run ends.
	last := -1
	for _, want := range []string{
		"What happened in the run with seed 7: step 3: answered GET https://x with garbage step 4: ✗ ReceivedAsync raised: boom",
		"What fuzzing covered:",
		"Fuzz results: Run with seed 7 ✗ step 51: 22 timers",
	} {
		at := strings.Index(flat, want)
		if at < 0 {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		} else if at < last {
			t.Errorf("%q is out of order:\n%s", want, out.String())
		}
		last = max(last, at)
	}
	if strings.Contains(flat, "Why it matters") {
		t.Errorf("output explains the finding kind, which the docs do:\n%s", out.String())
	}
}

// Fuzz has no frame left once it ends, so its output says the verdict and
// nothing about checks it doesn't run.
func TestFuzzTextEndsWithItsVerdict(t *testing.T) {
	checks := validationChecks{fuzz: &fuzzOptions{}}
	passed := validationOut{Valid: true, Issues: []validationIssue{}, checks: checks,
		Warnings: []validationIssue{{Code: "proxy_rules_unknown", Proxy: "media_service", Message: "no rules", check: checkProxies}}}
	addFuzzFindings([]fuzz.Result{{Seed: 1, Stats: fuzz.Stats{Started: true}}}, 50, nil, &passed)
	failed := validationOut{Issues: []validationIssue{}, Warnings: []validationIssue{}, checks: checks}
	addFuzzFindings([]fuzz.Result{{Seed: 2, Stats: fuzz.Stats{Started: true},
		Failures: []fuzz.Finding{{Code: "fuzz_driver_error", Message: "boom", Step: 3}}}}, 50, nil, &failed)
	for i := range failed.Issues {
		failed.Issues[i].check = checkFuzz
	}
	for _, tc := range []struct {
		report     validationOut
		want, lack []string
	}{
		{passed, []string{"✓ Fuzz passed: 1 run of 50 steps", "What fuzzing checks: https://go.driverforge.com/cli-fuzz"},
			[]string{"Driver checks", "can't check", "What each check covers"}},
		{failed, []string{"✗ step 3: boom"}, []string{"Driver checks", "Fuzz passed"}},
	} {
		var out bytes.Buffer
		renderValidation(&out, tc.report)
		for _, want := range tc.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("output lacks %q:\n%s", want, out.String())
			}
		}
		for _, lack := range tc.lack {
			if strings.Contains(out.String(), lack) {
				t.Errorf("output has %q:\n%s", lack, out.String())
			}
		}
	}
}

func TestFuzzTextListsFindingsUnderTheirRun(t *testing.T) {
	runs := []fuzz.Result{
		{Seed: 11, Stats: fuzz.Stats{Started: true}, Trace: []string{"1: moved the clock 5 s"},
			Failures: []fuzz.Finding{{Code: "fuzz_driver_error", Message: "OnDone raised: a", Step: 41}}},
		{Seed: 22, Stats: fuzz.Stats{Started: true},
			Failures: []fuzz.Finding{
				{Code: "fuzz_driver_error", Message: "ExecuteCommand raised: b", Step: 5},
				{Code: "fuzz_driver_error", Message: "OnPropertyChanged raised: b", Step: 7},
			}},
		{Seed: 33, Stats: fuzz.Stats{Started: true},
			Failures: []fuzz.Finding{{Code: "fuzz_driver_error", Message: "OnDone raised: a", Step: 3}}},
		{Seed: 44, Stats: fuzz.Stats{Started: true}},
	}
	report := validationOut{Issues: []validationIssue{}, Warnings: []validationIssue{}}
	addFuzzFindings(runs, 50, nil, &report)
	for i := range report.Issues {
		report.Issues[i].check = checkFuzz
	}
	var out bytes.Buffer
	renderValidationResults(&out, report)
	flat := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{
		"Fuzz results: 3 of 4 runs found problems " +
			"Run with seed 11 · replay it step by step: driverforge fuzz --seed 11 ✗ step 41: OnDone raised: a · also in 1 other run " +
			"Run with seed 22 · replay it step by step: driverforge fuzz --seed 22 ✗ step 5: ExecuteCommand raised: b ✗ step 7: OnPropertyChanged raised: b " +
			"1 more run found the same problems: seeds 33.",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if got := report.Issues[0].OtherSeeds; !slices.Equal(got, []int64{33}) {
		t.Errorf("other_seeds = %v, want [33]", got)
	}
	if got := failedDetail(report, checkFuzz, 3); got != "3 problems · found in 3 of 4 runs" {
		t.Errorf("row = %q", got)
	}
	if strings.Contains(flat, "What happened") {
		t.Errorf("fuzzing with several runs lists one run's steps:\n%s", out.String())
	}
	if strings.Contains(flat, "seed 22, step") {
		t.Errorf("findings repeat their seed:\n%s", out.String())
	}
}

func TestAPIVersionsPrintsTheTableTheOSCheckUses(t *testing.T) {
	stubAPIVersions(t)
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	out, code := runCompatibilityCommand(t, t.TempDir(), "api-versions")
	if code != 0 {
		t.Fatalf("api-versions exited %d: %s", code, out)
	}
	versions, _ := decode(t, out)["versions"].(map[string]any)
	if versions["C4:SendToProxy"] != "1.6.0" {
		t.Errorf("C4:SendToProxy = %v", versions["C4:SendToProxy"])
	}
}

func TestBuildSuggestsFuzzingOncePerProject(t *testing.T) {
	dir := writeBuildableProject(t)
	writeTemplateFixture(t, dir, "src/driver.xml", `<devicedata><name>T</name><version>1</version>
<proxies qty="1"><proxy proxybindingid="5001">light_v2</proxy></proxies>
<config><script file="driver.lua"/></config></devicedata>`)
	first, code := runCompatibilityCommand(t, dir, "build", "--dry-run", "--no-tui")
	if code != 0 || !strings.Contains(first, "driverforge fuzz") || !strings.Contains(first, "light_v2") {
		t.Fatalf("first build (%d):\n%s", code, first)
	}
	second, _ := runCompatibilityCommand(t, dir, "build", "--dry-run", "--no-tui")
	if strings.Contains(second, "driverforge fuzz") {
		t.Errorf("second build suggested fuzzing again:\n%s", second)
	}
}

func TestHarnessInstallListsWhatToInstallFirst(t *testing.T) {
	dir := t.TempDir()
	out, code := runCompatibilityCommand(t, dir, "harness", "install", "--no-tui", "--lua", filepath.Join(dir, "no-such-lua"))
	if code == 0 || !strings.Contains(out, "Before installing Harness") || !strings.Contains(out, "harness install") {
		t.Fatalf("exited %d:\n%s", code, out)
	}
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	out, _ = runCompatibilityCommand(t, dir, "harness", "install", "--lua", filepath.Join(dir, "no-such-lua"))
	if !strings.Contains(out, `"runtime_unavailable"`) || !strings.Contains(out, `"steps"`) {
		t.Errorf("structured output: %s", out)
	}
}

func TestHarnessInstallRejectsADirectoryWithoutARockspec(t *testing.T) {
	if _, err := exec.LookPath("luarocks"); err != nil {
		t.Skip("needs luarocks on PATH to reach the --from check")
	}
	dir := t.TempDir()
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	out, code := runCompatibilityCommand(t, dir, "harness", "install", "--lua", "sh", "--from", dir)
	if code == 0 || !strings.Contains(out, "isn't a Harness checkout") {
		t.Errorf("exited %d: %s", code, out)
	}
}

// The setup steps install only what this machine lacks.
func TestFuzzSetupListsOnlyWhatIsMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	steps := fuzzPrerequisiteSteps(filepath.Join(t.TempDir(), "no-such-lua"))
	if len(steps) != 1 || !strings.Contains(steps[0].Title, "Lua 5.1 or LuaJIT") || !strings.Contains(steps[0].Title, "LuaRocks") {
		t.Fatalf("steps = %+v", steps)
	}
	if strings.Contains(steps[0].Title, "headers") {
		t.Errorf("names Lua headers when Lua itself is missing: %q", steps[0].Title)
	}
	if joinAnd([]string{"a", "b", "c"}) != "a, b and c" || joinAnd([]string{"a"}) != "a" {
		t.Error("joinAnd")
	}
}

// Root gets no sudo, which slim images lack.
func TestFuzzSetupPrefixesSudoOnlyForOtherUsers(t *testing.T) {
	if runtime.GOOS != "linux" || !hasCommand("apt-get") {
		t.Skip("apt-only")
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	steps := fuzzPrerequisiteSteps(filepath.Join(t.TempDir(), "no-such-lua"))
	if len(steps) == 1 && strings.HasPrefix(steps[0].Command, "sudo ") == (os.Geteuid() == 0) {
		t.Errorf("command = %q as uid %d", steps[0].Command, os.Geteuid())
	}
}
