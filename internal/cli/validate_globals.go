package cli

import (
	"fmt"

	"github.com/driverforge/cli/internal/lualint"
)

// validateGlobals reports reads of globals that no Lua file in any build
// defines and the controller doesn't provide. Files under the source directory
// are taken together, so a global defined only in one build configuration
// still counts as defined.
func validateGlobals(program *luaProgram, report *validationOut) {
	program.reportParseErrors(report)
	if program.parseErr {
		return
	}
	defined := map[string]bool{}
	for _, file := range program.files {
		for name := range file.analysis.GlobalWrites {
			defined[name] = true
		}
	}
	for _, file := range program.files {
		if file.sdk {
			continue
		}
		for _, ref := range file.analysis.GlobalReads {
			if ref.Ignored || ref.Guarded || defined[ref.Name] || lualint.Environment[ref.Name] {
				continue
			}
			report.addIssue(validationIssue{Code: "global_undefined", File: file.relative, Line: ref.Line, Name: ref.Name,
				Message: fmt.Sprintf("global %q is read but no build defines it", ref.Name)})
		}
	}
}
