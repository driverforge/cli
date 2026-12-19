package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/driverforge/cli/internal/ui"
)

// validationHeadline is the frame's closing line.
func validationHeadline(report validationOut) string {
	skipped := 0
	for _, warning := range report.Warnings {
		if _, ok := skippedChecks[warning.Code]; ok {
			skipped++
		}
	}
	switch {
	case !report.Valid:
		return "Driver checks failed"
	case skipped > 0:
		return fmt.Sprintf("Driver checks passed, %d skipped", skipped)
	default:
		return "Driver checks passed"
	}
}

// declaredProxiesDetail names the declared proxies for the proxies row, marking those
// Driverforge has no rules for yet: nothing about them was checked.
func declaredProxiesDetail(report validationOut) string {
	unknown := unknownProxies(report)
	names := make([]string, 0, len(report.DeclaredProxies))
	for _, proxy := range report.DeclaredProxies {
		if slices.Contains(unknown, proxy) {
			proxy += " (not checked yet)"
		}
		names = append(names, proxy)
	}
	return strings.Join(names, ", ")
}

// unknownProxies are the declared proxies Driverforge has no rules for yet.
// That's a gap in Driverforge, not a problem with the driver, so text output
// says so in a tip rather than among the results.
func unknownProxies(report validationOut) []string {
	var proxies []string
	for _, warning := range report.Warnings {
		if warning.Code == "proxy_rules_unknown" {
			proxies = append(proxies, warning.Proxy)
		}
	}
	return proxies
}

// renderValidationResults prints what the checks found below the frame. The
// findings come last, so they are what is on screen when the run ends.
func renderValidationResults(out io.Writer, report validationOut) {
	fuzz := report.Fuzz
	if fuzz != nil {
		if fuzz.Trace != nil {
			ui.Fprintln(out, "\n"+ui.Heading(fmt.Sprintf("What happened in the run with seed %d:", fuzz.Trace.Seed)))
			for _, step := range fuzz.Trace.Steps {
				ui.Fprintln(out, ui.Muted("  step "+step))
			}
		}
		if lines := fuzzCoverageLines(fuzz); len(lines) > 0 {
			ui.Fprintln(out, "\n"+ui.Heading("What fuzzing covered:")+"\n"+ui.Muted("  "+strings.Join(lines, "\n  ")))
		}
	}
	for _, name := range []string{checkProxies, checkOS, checkXML, checkNames, checkFuzz} {
		if name == checkFuzz {
			renderFuzzResults(out, report)
			continue
		}
		var lines []string
		for _, issue := range report.Issues {
			if issue.check == name {
				lines = append(lines, ui.ErrorLine(validationMessage(issue, "error")))
			}
		}
		for _, warning := range report.Warnings {
			if _, skip := skippedChecks[warning.Code]; !skip && warning.Code != "proxy_rules_unknown" && warning.check == name {
				lines = append(lines, ui.WarnLine(validationMessage(warning, "warning")))
			}
		}
		if len(lines) > 0 {
			ui.Fprintln(out, "\n"+ui.Heading(checkTitle(name)+" results:")+"\n\n"+strings.Join(lines, "\n"))
		}
	}
	var tips []string
	for _, warning := range report.Warnings {
		if skip, ok := skippedChecks[warning.Code]; ok {
			tip := skip.enable
			if tip == "" {
				// The warning itself says why, and what to do.
				tip = capitalise(warning.Message) + "."
			}
			tips = append(tips, ui.Tip(tip))
		}
	}
	// Fuzz's coverage already says when a proxy has no rules yet.
	if unknown := unknownProxies(report); len(unknown) > 0 && report.checks.fuzz == nil {
		noun, its := "the "+unknown[0]+" proxy", "its"
		if len(unknown) > 1 {
			noun, its = "the "+strings.Join(unknown[:len(unknown)-1], ", ")+" and "+unknown[len(unknown)-1]+" proxies", "their"
		}
		tips = append(tips, ui.Note(fmt.Sprintf("Driverforge can't check %s yet. We're adding more proxies, and the build will check %s commands and notifications once they're supported, with nothing to change on your side.", noun, its)))
	}
	explained := checksExplained()
	if report.checks.fuzz != nil {
		explained = ui.Muted("What fuzzing checks: " + checkURL(checkFuzz))
	}
	ui.Fprintln(out, "\n"+strings.Join(append(tips, explained), "\n"))
	fuzzVerdict(out, report)
}

// failedDetail is a failed check's row: its problems, and for fuzz how many
// runs found them. A run isn't what failed: it found a problem in
// the driver.
func failedDetail(report validationOut, name string, problems int) string {
	detail := count(problems, "problem")
	if f := report.Fuzz; name == checkFuzz && f != nil && f.Runs > 1 {
		detail += fmt.Sprintf(" · found in %d of %s", len(f.FailedSeeds), count(f.Runs, "run"))
	}
	return detail
}

// renderFuzzResults lists fuzz's findings under the first run that found
// each, with the command that replays it. A finding is listed once, so a
// later run that found only those is counted rather than listed.
func renderFuzzResults(out io.Writer, report validationOut) {
	var seeds []int64
	lines := map[int64][]string{}
	add := func(issue validationIssue, line func(string) string) {
		if issue.check != checkFuzz {
			return
		}
		if _, ok := lines[issue.Seed]; !ok {
			seeds = append(seeds, issue.Seed)
		}
		text := line(issue.finding)
		if n := len(issue.OtherSeeds); n > 0 {
			text += ui.Muted(" · also in " + count(n, "other run"))
		}
		lines[issue.Seed] = append(lines[issue.Seed], "  "+text)
	}
	for _, issue := range report.Issues {
		add(issue, ui.ErrorLine)
	}
	for _, warning := range report.Warnings {
		add(warning, ui.WarnLine)
	}
	if len(seeds) == 0 {
		return
	}
	heading := checkTitle(checkFuzz) + " results:"
	if f := report.Fuzz; f != nil && f.Runs > 1 && len(f.FailedSeeds) > 0 {
		heading = fmt.Sprintf("%s results: %d of %s found problems", checkTitle(checkFuzz), len(f.FailedSeeds), count(f.Runs, "run"))
	}
	ui.Fprintln(out, "\n"+ui.Heading(heading))
	for _, seed := range seeds {
		title := fmt.Sprintf("\nRun with seed %d ", seed) + ui.Muted(fmt.Sprintf("· replay it step by step: driverforge fuzz --seed %d", seed))
		if f := report.Fuzz; f != nil && f.Trace != nil && f.Trace.Seed == seed {
			// Its steps are above: this is the replay.
			title = fmt.Sprintf("\nRun with seed %d", seed)
		}
		ui.Fprintln(out, title+"\n"+strings.Join(lines[seed], "\n"))
	}
	var repeats []string
	if f := report.Fuzz; f != nil {
		for _, seed := range f.FailedSeeds {
			if _, listed := lines[seed]; !listed {
				repeats = append(repeats, fmt.Sprint(seed))
			}
		}
	}
	if n := len(repeats); n > 0 {
		shown := repeats
		if n > 5 {
			shown = append(repeats[:5:5], fmt.Sprintf("and %d more", n-5))
		}
		noun := "run"
		if n > 1 {
			noun = "runs"
		}
		ui.Fprintln(out, "\n"+ui.Muted(fmt.Sprintf("%d more %s found the same problems: seeds %s.", n, noun, strings.Join(shown, ", "))))
	}
}

// fuzzVerdict closes fuzzing that passed, since fuzz has no frame left to
// say so: what it ran, and any warnings it passed with. A failure ends with
// its findings instead.
func fuzzVerdict(out io.Writer, report validationOut) {
	f := report.Fuzz
	if f == nil || report.checks.fuzz == nil || failsValidation(report, report.checks) {
		return
	}
	verdict := fmt.Sprintf("Fuzz passed: %s of %d steps", count(f.Runs, "run"), f.Steps)
	if n := len(findingWarnings(report)); n > 0 {
		verdict += " · " + count(n, "warning")
	}
	ui.Fprintln(out, "\n"+ui.Success(verdict))
}

// checkTitle capitalises a check's name for a heading.
func checkTitle(name string) string {
	if name == checkXML {
		return name
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

func checkURL(name string) string {
	if name == checkFuzz {
		return docsBaseURL + "/" + commandSlugPrefix + "fuzz"
	}
	return checksDocs + "#" + checkAnchors[name]
}

// checkLink is a check's name, linked to its explanation in terminals that
// support hyperlinks.
func checkLink(name string) string {
	return ui.Link(checkURL(name), name)
}

// checksExplained says where every check is explained, for terminals that
// don't make the check names clickable.
func checksExplained() string {
	return ui.Muted("What each check covers: " + checksDocs)
}

// renderValidation draws a validate run without a frame: a result card with
// a row per check, then the results as after the frame.
func renderValidation(out io.Writer, report validationOut) {
	skipped := map[string]string{}
	for _, warning := range report.Warnings {
		if skip, ok := skippedChecks[warning.Code]; ok {
			skipped[skip.check] = skip.reason
		}
	}
	checks := ui.Checks{Subject: "Driver checks"}
	row := func(requested bool, name, detail string) {
		if !requested {
			return
		}
		r := ui.CheckRow{Name: name, URL: checkURL(name), Status: ui.CheckPassed, Detail: detail}
		switch {
		case report.failed[name] > 0:
			r.Status, r.Detail = ui.CheckFailed, failedDetail(report, name, report.failed[name])
		case skipped[name] != "":
			r.Status, r.Detail = ui.CheckSkipped, skipped[name]
		}
		checks.Rows = append(checks.Rows, r)
	}
	osDetail := ""
	if report.MinimumOS != "" {
		osDetail = fmt.Sprintf("OS %s and later", report.MinimumOS)
	}
	proxiesDetail := "driver.xml declares none"
	if len(report.DeclaredProxies) > 0 {
		proxiesDetail = declaredProxiesDetail(report)
	}
	row(report.checks.proxies, checkProxies, proxiesDetail)
	row(report.checks.os, checkOS, osDetail)
	row(report.checks.xml, checkXML, "")
	row(report.checks.names, checkNames, "")
	if fuzz := report.Fuzz; fuzz != nil {
		row(true, checkFuzz, fuzzDetail(fuzz))
	}
	if report.checks.fuzz == nil {
		ui.Fprintln(out, "\n"+ui.ChecksBlock(checks))
	}
	renderValidationResults(out, report)
}

// count words a count of a noun: "1 problem", "2 problems".
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// validationMessage words an issue as build does its diagnostics:
// "file(line): error code: message", which editors can jump to.
func validationMessage(issue validationIssue, severity string) string {
	message := issue.Message
	if issue.URL != "" {
		message += " (" + issue.URL + ")"
	}
	if issue.File == "" {
		return message
	}
	location := issue.File
	if issue.Line != 0 {
		location += fmt.Sprintf("(%d)", issue.Line)
	}
	return fmt.Sprintf("%s: %s %s: %s", location, severity, issue.Code, message)
}
