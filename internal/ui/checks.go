package ui

import (
	"fmt"
	"image/color"
	"strings"
)

// CheckStatus is how one check of a multi-check run ended.
type CheckStatus int

const (
	CheckPassed CheckStatus = iota
	CheckSkipped
	CheckFailed
)

// CheckRow is one check in a ChecksBlock: its name, outcome, and an optional
// detail (what it checked against, or why it was skipped).
type CheckRow struct {
	Name   string
	Status CheckStatus
	Detail string
	// URL, when set, is where the check is explained; the name links to it.
	URL string
}

// Checks is a multi-check run for ChecksBlock to render.
type Checks struct {
	// Subject names what was checked, for the headline ("Driver checks").
	Subject string
	Rows    []CheckRow
	// Problems are the failures, one line each (file:line: message).
	Problems []string
	// Notes are advisories that don't fail the run.
	Notes []string
	// Tips say how to fix a problem or let a skipped check run.
	Tips []string
}

// ChecksBlock renders a multi-check run (build checks, fuzz) in the shape
// of the other result cards: a left-bar block headed by the outcome, a row per
// check, the problems and advisories, then 💡 tips. The bar is green when
// every check that ran passed, amber when one was skipped, and red when one
// failed; an advisory alone leaves a pass green.
func ChecksBlock(c Checks) string {
	passed, skipped, failed := 0, 0, 0
	for _, row := range c.Rows {
		switch row.Status {
		case CheckPassed:
			passed++
		case CheckSkipped:
			skipped++
		case CheckFailed:
			failed++
		}
	}

	accent := color.Color(colOk)
	head := okStyle.Render("✓ " + c.Subject + " passed")
	switch {
	case failed > 0:
		accent = colRed
		head = errStyle.Render("✗ " + c.Subject + " failed")
	case passed == 0:
		accent = colAmber
		head = warnStyle.Render("⚠ Nothing was checked")
	case skipped > 0:
		accent = colAmber
		head = warnStyle.Render("⚠ " + c.Subject + " passed")
	}
	if skipped > 0 {
		head += mutedStyle.Render(fmt.Sprintf("  %d skipped", skipped))
	}

	lines := []string{head}
	if len(c.Rows) > 0 {
		width := 0
		for _, row := range c.Rows {
			width = max(width, len(row.Name))
		}
		lines = append(lines, "")
		for _, row := range c.Rows {
			name := keyStyle.Render(row.Name)
			if row.URL != "" {
				name = Link(row.URL, name)
			}
			line := name + strings.Repeat(" ", width-len(row.Name)+2) + checkStatus(row.Status)
			if row.Detail != "" {
				// Line the details up: "skipped" is the longest status.
				pad := len("skipped") - len(checkWord(row.Status))
				line += mutedStyle.Render(strings.Repeat(" ", pad+2) + row.Detail)
			}
			lines = append(lines, line)
		}
	}
	if len(c.Problems) > 0 || len(c.Notes) > 0 {
		lines = append(lines, "")
		for _, p := range c.Problems {
			lines = append(lines, blockRow(colRed, false, "✗ "+p))
		}
		for _, n := range c.Notes {
			lines = append(lines, blockRow(colAmber, false, "⚠ "+n))
		}
	}
	for i, tip := range c.Tips {
		if i == 0 {
			lines = append(lines, "")
		}
		lines = append(lines, blockRow(colTip, true, " 💡  "+linkify(tip)))
	}
	return calloutBlock(accent, lines)
}

func checkWord(s CheckStatus) string {
	switch s {
	case CheckSkipped:
		return "skipped"
	case CheckFailed:
		return "failed"
	default:
		return "passed"
	}
}

func checkStatus(s CheckStatus) string {
	switch s {
	case CheckSkipped:
		return mutedStyle.Render("skipped")
	case CheckFailed:
		return errStyle.Render("failed")
	default:
		return okStyle.Render("passed")
	}
}
