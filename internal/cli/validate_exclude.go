package cli

import (
	"fmt"
	"path"
	"strings"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/luaignore"
)

// exclusions are checks.exclude's patterns: Lua validate reads, so its
// definitions and handlers count, but doesn't report findings in.
type exclusions struct {
	patterns []string
	used     []bool
}

func loadExclusions(cfg *driverforgeconfig.Config) (*exclusions, error) {
	e := &exclusions{}
	if cfg == nil || cfg.Checks == nil {
		return e, nil
	}
	for _, pattern := range cfg.Checks.Exclude {
		clean := strings.Trim(path.Clean(strings.TrimPrefix(strings.TrimSpace(pattern), "./")), "/")
		if clean == "" || clean == "." || strings.HasPrefix(clean, "..") {
			return nil, excludeErr(pattern, "use a path inside the project, such as src/vendor")
		}
		for _, segment := range strings.Split(clean, "/") {
			if _, err := path.Match(segment, ""); err != nil {
				return nil, excludeErr(pattern, "check its * ? and [ ] syntax")
			}
		}
		e.patterns = append(e.patterns, clean)
	}
	e.used = make([]bool, len(e.patterns))
	return e, nil
}

func excludeErr(pattern, hint string) error {
	return clierr.WithCode(clierr.User(fmt.Sprintf("checks.exclude %q in .driverforge/config.json isn't a valid path pattern", pattern), hint), codeInvalidConfig)
}

// match reports whether relative, slash-separated from the project root, is
// excluded, noting which patterns matched.
func (e *exclusions) match(relative string) bool {
	matched := false
	for i, pattern := range e.patterns {
		if globMatch(strings.Split(pattern, "/"), strings.Split(relative, "/")) {
			e.used[i] = true
			matched = true
		}
	}
	return matched
}

// globMatch matches path segments against pattern segments, where ** spans
// any number of segments. A pattern that matches a leading directory
// matches everything under it.
func globMatch(pattern, segments []string) bool {
	if len(pattern) == 0 {
		return true // the pattern named a directory the path is under
	}
	if pattern[0] == "**" {
		for skip := 0; skip <= len(segments); skip++ {
			if globMatch(pattern[1:], segments[skip:]) {
				return true
			}
		}
		return false
	}
	if len(segments) == 0 {
		return false
	}
	ok, _ := path.Match(pattern[0], segments[0])
	return ok && globMatch(pattern[1:], segments[1:])
}

// reportUnusedIgnores warns about kind's ignore comments in the project's own
// Lua that skipped nothing this run.
func (p *luaProgram) reportUnusedIgnores(kind string, report *validationOut) {
	for _, file := range p.files {
		if !file.owned() {
			continue
		}
		for _, d := range file.ignores.Unused(kind) {
			report.Warnings = append(report.Warnings, unusedIgnore(file.relative, d))
		}
	}
}

func unusedIgnore(file string, d *luaignore.Directive) validationIssue {
	message := fmt.Sprintf("%s skips nothing here; remove it", d.Text())
	if d.File {
		message = fmt.Sprintf("%s skips nothing in this file; remove it", d.Text())
	} else if d.Target == 0 {
		message = fmt.Sprintf("%s isn't followed by a line of code, so it skips nothing", d.Text())
	}
	return validationIssue{Code: "ignore_unused", File: file, Line: d.Line, Message: message}
}

// reportIgnoreSetup warns about ignore comments naming no check and
// checks.exclude patterns that match no Lua file.
func (p *luaProgram) reportIgnoreSetup(report *validationOut) {
	for _, file := range p.files {
		if !file.owned() {
			continue
		}
		for _, d := range file.ignores.Unknown() {
			report.Warnings = append(report.Warnings, validationIssue{Code: "ignore_unknown", File: file.relative, Line: d.Line,
				Message: fmt.Sprintf("%s isn't an ignore comment the checks know: use driverforge:ignore-os, -names, -xml or -proxy, or ignore-file- with one of them", d.Text())})
		}
		for _, d := range file.ignores.Misplaced() {
			report.Warnings = append(report.Warnings, validationIssue{Code: "ignore_misplaced", File: file.relative, Line: d.Line,
				Message: fmt.Sprintf("%s skips nothing after the file's first line of code; move it to the top of the file", d.Text())})
		}
	}
	for i, pattern := range p.exclusions.patterns {
		if !p.exclusions.used[i] {
			report.Warnings = append(report.Warnings, validationIssue{Code: "exclude_unused", File: ".driverforge/config.json",
				Message: fmt.Sprintf("checks.exclude %q matches no Lua file", pattern)})
		}
	}
}
