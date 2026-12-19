package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/driverforge/cli/internal/ui"
	"github.com/driverforge/cli/internal/userconfig"
)

// fuzzHintsFile records, per project source directory, whether the build has
// suggested fuzzing or the project has been fuzzed, so the suggestion appears
// once.
const fuzzHintsFile = "fuzz-hints.json"

type fuzzHints struct {
	Projects map[string]string `json:"projects"` // source dir → "suggested" or "fuzzed"
}

func fuzzHintKey(srcDir string) string {
	if abs, err := filepath.Abs(srcDir); err == nil {
		return abs
	}
	return srcDir
}

func recordFuzzHint(srcDir, state string) {
	hints := userconfig.Load[fuzzHints](fuzzHintsFile)
	if hints.Projects == nil {
		hints.Projects = map[string]string{}
	}
	hints.Projects[fuzzHintKey(srcDir)] = state
	_ = userconfig.Save(fuzzHintsFile, hints)
}

// suggestFuzz tells a person, once per project, that a driver presenting a
// proxy can be fuzzed. It's said once because fuzzing needs a local runtime
// a person may choose not to install; skills tell coding agents instead.
func suggestFuzz(out io.Writer, srcDir string, report *validationOut) {
	if report == nil || len(report.DeclaredProxies) == 0 || structured() {
		return
	}
	hints := userconfig.Load[fuzzHints](fuzzHintsFile)
	if hints.Projects[fuzzHintKey(srcDir)] != "" {
		return
	}
	ui.Fprintln(out, "\n"+ui.Tip(fmt.Sprintf(
		"This driver presents the %s proxy. `driverforge fuzz` sends it the proxy's commands, runs driver.xml's programming and breaks its connections, to find what the checks can't: %s",
		strings.Join(report.DeclaredProxies, ", "), checkURL(checkFuzz))))
	recordFuzzHint(srcDir, "suggested")
}
