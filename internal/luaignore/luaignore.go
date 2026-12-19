// Package luaignore reads the comments that tell validate to skip a finding:
// "-- driverforge:ignore-<check> [names] [-- reason]".
//
// A comment applies to the code on its own line or, standing alone, to the
// next line of code (further comment lines between are skipped). One comment
// can carry several directives, and several comments can stack above a line.
// "driverforge:ignore-file-<check>" covers the whole file, and goes before
// its first line of code.
// The set records which directives suppressed something, so validate can
// report the ones that no longer do.
package luaignore

import (
	"slices"
	"strings"

	"github.com/driverforge/cli/internal/initdriver"
)

// The checks a directive can name, as in driverforge:ignore-<kind>.
const (
	OS    = "os"    // a DriverWorks call newer than the minimum OS; names narrow it to those calls
	Names = "names" // an undefined name; names narrow it to those names
	XML   = "xml"   // a property driver.xml doesn't declare
	Proxy = "proxy" // a C4:SendToProxy the proxy rules flag
)

const prefix = "driverforge:"

// Directive is one driverforge: directive in a comment.
type Directive struct {
	// Kind is the check after "ignore-", or the whole directive when it
	// isn't an ignore (and so isn't known).
	Kind string
	// Names narrow an os or names directive.
	Names []string
	// Line is where the comment is; Target the line of code it covers, or 0
	// when no code follows it.
	Line, Target int
	// File marks an ignore-file- directive, which covers every line.
	File bool
	// Misplaced marks an ignore-file- directive after the first line of
	// code, which covers nothing.
	Misplaced bool
	used      bool
}

// Text is the directive as written, for messages.
func (d *Directive) Text() string {
	text := prefix + "ignore-" + d.Kind
	if d.File {
		text = prefix + "ignore-file-" + d.Kind
	}
	if !Known(d.Kind) {
		text = prefix + d.Kind
	}
	return strings.Join(append([]string{text}, d.Names...), " ")
}

// Known reports whether kind names a check a directive can skip.
func Known(kind string) bool { return kind == OS || kind == Names || kind == XML || kind == Proxy }

// Set is the directives in one Lua file.
type Set struct{ directives []*Directive }

// Parse reads the directives in Lua source.
func Parse(src []byte) *Set {
	comments, code := initdriver.CommentLines(src)
	firstCode := 0
	for line := range code {
		if firstCode == 0 || line < firstCode {
			firstCode = line
		}
	}
	set := &Set{}
	for line, text := range comments {
		target := line
		if !code[line] {
			target = 0
			for next := line + 1; ; next++ {
				if code[next] {
					target = next
					break
				}
				if _, comment := comments[next]; !comment {
					break
				}
			}
		}
		for _, d := range parseComment(text, line, target) {
			d.Misplaced = d.File && firstCode != 0 && line > firstCode
			set.directives = append(set.directives, d)
		}
	}
	slices.SortFunc(set.directives, func(a, b *Directive) int { return a.Line - b.Line })
	return set
}

// parseComment reads a comment that starts with a directive. Each field
// starting "driverforge:" opens another; "--" starts the reason, which is
// free text.
func parseComment(text string, line, target int) []*Directive {
	fields := strings.Fields(text)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], prefix) {
		return nil
	}
	var directives []*Directive
	for _, field := range fields {
		if field == "--" {
			break
		}
		if name, ok := strings.CutPrefix(field, prefix); ok {
			kind, ignore := strings.CutPrefix(name, "ignore-")
			if !ignore {
				kind = name
			}
			file := false
			if rest, ok := strings.CutPrefix(kind, "file-"); ok && ignore {
				kind, file = rest, true
			}
			directives = append(directives, &Directive{Kind: kind, Line: line, Target: target, File: file})
			continue
		}
		last := directives[len(directives)-1]
		last.Names = append(last.Names, strings.TrimSuffix(field, ","))
	}
	return directives
}

// Use reports whether a directive of kind covers line for name, marking each
// one that does as used. Name is the call or global; xml and proxy
// directives cover the whole line.
func (s *Set) Use(line int, kind, name string) bool {
	covered := false
	for _, d := range s.directives {
		if d.Kind != kind || d.Misplaced || (!d.File && d.Target != line) {
			continue
		}
		if len(d.Names) == 0 || kind == XML || kind == Proxy || slices.Contains(d.Names, name) {
			d.used = true
			covered = true
		}
	}
	return covered
}

// Unused is the directives of kind that suppressed nothing.
func (s *Set) Unused(kind string) []*Directive {
	var unused []*Directive
	for _, d := range s.directives {
		if d.Kind == kind && !d.used && !d.Misplaced {
			unused = append(unused, d)
		}
	}
	return unused
}

// Misplaced is the ignore-file- directives after the first line of code.
func (s *Set) Misplaced() []*Directive {
	var misplaced []*Directive
	for _, d := range s.directives {
		if d.Misplaced && Known(d.Kind) {
			misplaced = append(misplaced, d)
		}
	}
	return misplaced
}

// Unknown is the directives naming no check a directive can skip.
func (s *Set) Unknown() []*Directive {
	var unknown []*Directive
	for _, d := range s.directives {
		if !Known(d.Kind) {
			unknown = append(unknown, d)
		}
	}
	return unknown
}
