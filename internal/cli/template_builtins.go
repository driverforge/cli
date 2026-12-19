package cli

import (
	"regexp"
	"strings"
	"time"

	"github.com/driverforge/cli/internal/buildinfo"
	"github.com/driverforge/cli/internal/scaffold"
)

// templateBuiltins are the variables every template can use: those derived
// from the project name, and cli_version, the release of this CLI, so a
// scaffolded CI config installs the CLI that created the project.
func templateBuiltins(name string, now time.Time) (map[string]string, error) {
	builtins, err := scaffold.Names(name, now)
	if err != nil {
		return nil, err
	}
	builtins["cli_version"] = templateCLIVersion(buildinfo.Version)
	return builtins, nil
}

var releaseVersionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// templateCLIVersion is a release version without its "v", or "latest" for a
// build that isn't a release.
func templateCLIVersion(version string) string {
	version = strings.TrimPrefix(version, "v")
	if !releaseVersionRe.MatchString(version) {
		return "latest"
	}
	return version
}
