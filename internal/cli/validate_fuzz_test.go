package cli

import (
	"strings"
	"testing"

	"github.com/driverforge/cli/internal/fuzz"
)

func TestFuzzFindingsAreReportedOnceWithTheirSeed(t *testing.T) {
	errorFinding := fuzz.Finding{Code: "fuzz_driver_error", Message: "ReceivedAsync raised: boom", Step: 4, Callback: "ReceivedAsync"}
	unanswered := fuzz.Finding{Code: "fuzz_command_unanswered", Message: "lock LOCK got nothing", Step: 51, Proxy: "lock", Name: "LOCK"}
	sessions := []fuzz.Session{
		{Seed: 11, Failures: []fuzz.Finding{errorFinding, {Code: "fuzz_timers_piling", Message: "22 timers", Step: 51}}, Warnings: []fuzz.Finding{unanswered}, Trace: []string{"1: command lock LOCK"}},
		{Seed: 12, Failures: []fuzz.Finding{errorFinding, {Code: "fuzz_timers_piling", Message: "30 timers", Step: 51}}, Warnings: []fuzz.Finding{unanswered}},
		{Seed: 13},
	}
	report := validationOut{Issues: []validationIssue{}, Warnings: []validationIssue{}}
	addFuzzFindings(sessions, 50, &report)
	if len(report.Issues) != 2 || len(report.Warnings) != 1 {
		t.Fatalf("issues %v, warnings %v", report.Issues, report.Warnings)
	}
	if report.Issues[0].Seed != 11 || !strings.HasPrefix(report.Issues[0].Message, "seed 11, step 4: ") {
		t.Errorf("issue = %+v", report.Issues[0])
	}
	if f := report.Fuzz; f.Sessions != 3 || len(f.FailedSeeds) != 2 || f.Trace.Seed != 11 {
		t.Errorf("summary = %+v", f)
	}
}

func TestFuzzFlagsNeedFuzz(t *testing.T) {
	dir := writeBuildableProject(t)
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	out, code := runCompatibilityCommand(t, dir, "validate", "--seed", "3")
	if code == 0 || !strings.Contains(out, "--seed needs --fuzz") {
		t.Fatalf("exited %d: %s", code, out)
	}
	out, code = runCompatibilityCommand(t, dir, "validate", "--fuzz", "--seed", "0")
	if code == 0 || !strings.Contains(out, "--seed must be from 1") {
		t.Fatalf("exited %d: %s", code, out)
	}
}
