package cli

import (
	"fmt"

	"github.com/driverforge/cli/internal/luaignore"
	"github.com/driverforge/cli/internal/lualint"
)

// validateNames reports reads of names with no local in scope that no Lua
// file in any build defines as a global and the controller doesn't provide.
// Files under the source directory are taken together, so a global defined
// only in one build configuration still counts as defined.
func validateNames(program *luaProgram, report *validationOut) {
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
		if !file.owned() {
			continue
		}
		for _, ref := range file.analysis.GlobalReads {
			if ref.Guarded || defined[ref.Name] || lualint.Environment[ref.Name] || file.ignores.Use(ref.Line, luaignore.Names, ref.Name) {
				continue
			}
			report.addIssue(validationIssue{Code: "name_undefined", File: file.relative, Line: ref.Line, Name: ref.Name,
				Message: fmt.Sprintf("%q isn't defined here: no local in scope or global anywhere has that name, so it reads as nil", ref.Name)})
		}
	}
	program.reportUnusedIgnores(luaignore.Names, report)
	program.reportIgnoreSetup(report)
}
