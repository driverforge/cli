package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/control4os"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/initdriver"
	"github.com/driverforge/cli/internal/luaignore"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/pkg/c4api"
)

// validateOS reads the minimum OS driver.xml declares and checks the
// DriverWorks calls against it. With no versions table it only reads the
// minimum.
func validateOS(proj project.Project, cfg *driverforgeconfig.Config, versions *c4api.VersionTable, report *validationOut) error {
	oldest, err := authoredMinimumOS(proj)
	if err != nil {
		return err
	}
	report.MinimumOS = oldest
	if oldest == "" {
		report.Warnings = append(report.Warnings, validationIssue{
			Code:    "supported_os_undeclared",
			Message: "driver.xml declares no <minimum_os_version>, so DriverWorks calls were not checked against an OS release",
		})
		return nil
	}
	minimum, err := control4os.Parse(oldest)
	if err != nil {
		return err
	}
	if versions == nil {
		return nil
	}

	// The embedded Driverforge SDK runs in every build, so the newest OS its
	// unguarded calls need is a floor for the whole driver. It is reported
	// once, as the floor, rather than call by call in code the developer
	// doesn't own. Excluded code is read the same way, but the newest OS it
	// needs is only a warning: the project chose not to vouch for it.
	excluded, err := loadExclusions(cfg)
	if err != nil {
		return err
	}
	bundle := filepath.Clean(initdriver.VendorBundlePath(proj.SrcDir, cfg.SDKDir))
	var own [][2]string
	sdk := osValidation{versions: *versions, report: report, quiet: true}
	vendored := osValidation{versions: *versions, report: report, quiet: true}
	err = walkLua(proj, func(path, relative string) error {
		switch {
		case filepath.Clean(path) == bundle:
			return sdk.checkFile(path, relative)
		case excluded.match(relative):
			return vendored.checkFile(path, relative)
		}
		own = append(own, [2]string{path, relative})
		return nil
	})
	if err != nil {
		return err
	}
	xmlFile, xml, err := readDriverXML(proj)
	if err != nil {
		return err
	}
	minimumLine := 0
	if at := bytes.Index(xml, []byte("<minimum_os_version")); at >= 0 {
		minimumLine = bytes.Count(xml[:at], []byte("\n")) + 1
	}
	floor := minimum
	if sdk.known && sdk.required.Compare(minimum) > 0 {
		floor = sdk.required
		report.SDKMinimumOS = sdk.required.String()
		report.Warnings = append(report.Warnings, validationIssue{Code: "minimum_os_below_sdk", File: xmlFile, Line: minimumLine, Since: sdk.required.String(),
			Message: fmt.Sprintf("minimum_os_version %s is older than OS %s, which the Driverforge SDK needs; raise it to %s", minimum, sdk.required, sdk.required)})
	}
	if vendored.known && vendored.required.Compare(floor) > 0 {
		report.Warnings = append(report.Warnings, validationIssue{Code: "minimum_os_below_excluded", File: xmlFile, Line: minimumLine,
			Since: vendored.required.String(), Call: vendored.newest.Call,
			Message: fmt.Sprintf("minimum_os_version %s is older than OS %s, which excluded code needs (%s at %s(%d)); raise it, or guard or ignore the call there",
				floor, vendored.required, vendored.newest.Call, vendored.newest.File, vendored.newest.Line)})
	}

	scan := osValidation{minimum: minimum, floor: floor, versions: *versions, report: report}
	for _, other := range []osValidation{sdk, vendored} {
		if other.known && (!scan.known || other.required.Compare(scan.required) > 0) {
			scan.required, scan.known = other.required, true
		}
		scan.unknown = scan.unknown || other.unknown
	}
	for _, file := range own {
		if err := scan.checkFile(file[0], file[1]); err != nil {
			return err
		}
	}
	scan.finish()
	return nil
}

// authoredMinimumOS is driver.xml's <minimum_os_version>, or "" without one.
func authoredMinimumOS(proj project.Project) (string, error) {
	_, xml, err := readDriverXML(proj)
	if err != nil {
		return "", err
	}
	authored, err := readAuthoredCompatibility(xml)
	if err != nil {
		return "", err
	}
	if authored.MinimumOS == "" {
		return "", nil
	}
	if _, err := control4os.Parse(authored.MinimumOS); err != nil {
		return "", clierr.WithCode(clierr.Wrap(err, "invalid minimum_os_version in driver.xml", "use a major.minor.patch OS release, e.g. 3.3.0"), codeInvalidConfig)
	}
	return authored.MinimumOS, nil
}

type osValidation struct {
	minimum control4os.Version // driver.xml's minimum_os_version
	// floor is the oldest OS the driver can run on: the minimum, or the
	// SDK's needs when they are newer. The driver's calls are checked
	// against it.
	floor    control4os.Version
	required control4os.Version // the newest OS an unguarded call needs
	known    bool
	unknown  bool
	// undocumented are the calls with no documented introduction version,
	// reported together: they may well be fine on the minimum.
	undocumented []string
	// quiet scans code the project doesn't own (the SDK, excluded files):
	// it only learns what the code requires, reporting nothing call by call.
	quiet bool
	// newest is the call that needs required, for messages.
	newest validationIssue
	// versions says when each DriverWorks call was introduced.
	versions c4api.VersionTable
	report   *validationOut
}

func (s *osValidation) checkFile(path, relative string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	calls, err := control4os.Calls(data, relative)
	if err != nil {
		s.report.addIssue(validationIssue{Code: "lua_parse_error", Message: err.Error(), File: relative})
		return nil
	}
	ignores := luaignore.Parse(data)
	for _, call := range calls {
		if call.Guarded {
			continue
		}
		if err := s.checkCall(relative, call, ignores); err != nil {
			return err
		}
	}
	if !s.quiet {
		for _, d := range ignores.Unused(luaignore.OS) {
			s.report.Warnings = append(s.report.Warnings, unusedIgnore(relative, d))
		}
	}
	return nil
}

// checkCall weighs one unguarded call. An ignore comment covers a call that
// would otherwise be reported (or, in code the project doesn't own, would
// raise what it requires); a call it covers is left out entirely.
func (s *osValidation) checkCall(file string, call control4os.Call, ignores *luaignore.Set) error {
	since := s.versions.Since(call.Name)
	if since == "" {
		if ignores.Use(call.Line, luaignore.OS, call.Name) {
			return nil
		}
		s.unknown = true
		if !s.quiet && !slices.Contains(s.undocumented, call.Name) {
			s.undocumented = append(s.undocumented, call.Name)
		}
		return nil
	}
	release, err := control4os.Parse(since)
	if err != nil {
		return err
	}
	if (s.quiet || release.Compare(s.floor) > 0) && ignores.Use(call.Line, luaignore.OS, call.Name) {
		return nil
	}
	if !s.known || release.Compare(s.required) > 0 {
		s.required = release
		s.newest = validationIssue{File: file, Line: call.Line, Call: call.Name}
	}
	s.known = true
	if !s.quiet && release.Compare(s.floor) > 0 {
		// A warning: the call fails only on controllers older than it.
		s.report.Warnings = append(s.report.Warnings, validationIssue{
			Code: "api_requires_newer_os", File: file, Line: call.Line, Call: call.Name, Since: since,
			Message: fmt.Sprintf("%s requires OS %s, newer than %s", call.Name, since, s.floorName()),
		})
	}
	return nil
}

// floorName says what the floor is, for messages.
func (s *osValidation) floorName() string {
	if s.floor.Compare(s.minimum) > 0 {
		return fmt.Sprintf("OS %s, the oldest the Driverforge SDK runs on", s.floor)
	}
	return fmt.Sprintf("driver.xml's minimum_os_version %s", s.minimum)
}

func (s *osValidation) finish() {
	if n := len(s.undocumented); n > 0 {
		slices.Sort(s.undocumented)
		s.report.Warnings = append(s.report.Warnings, validationIssue{
			Code: "os_version_unknown", Calls: s.undocumented,
			Message: fmt.Sprintf("%s no documented introduction version, so weren't checked against the minimum: %s",
				undocumentedCalls(n), strings.Join(s.undocumented, ", ")),
		})
	}
	if !s.known || s.unknown || len(s.report.Issues) != 0 {
		return
	}
	s.report.RequiredByCalls = s.required.String()
	if s.required.Compare(s.minimum) < 0 {
		s.report.Warnings = append(s.report.Warnings, validationIssue{
			Code:    "older_os_possible",
			Message: fmt.Sprintf("every DriverWorks call the driver makes unguarded is available from OS %s, so driver.xml's minimum_os_version %s could be lowered", s.required, s.minimum),
		})
	}
}

func undocumentedCalls(n int) string {
	if n == 1 {
		return "1 DriverWorks call has"
	}
	return fmt.Sprintf("%d DriverWorks calls have", n)
}
