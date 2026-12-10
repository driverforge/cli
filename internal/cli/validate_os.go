package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/driverforge/cli/internal/control4os"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/pkg/c4api"
)

func validateOS(proj project.Project, cfg *driverforgeconfig.Config, report *validationOut) error {
	oldest, err := projectMinimumOS(cfg)
	if err != nil {
		return err
	}
	report.MinimumOS = oldest
	if oldest == "" {
		report.Warnings = append(report.Warnings, validationIssue{
			Code: "supported_os_undeclared", Message: "set supportedOs in .driverforge/config.json to check DriverWorks API availability",
		})
		return nil
	}
	minimum, err := control4os.Parse(oldest)
	if err != nil {
		return err
	}
	scan := osValidation{minimum: minimum, report: report}
	err = filepath.WalkDir(proj.SrcDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() != "." && strings.HasPrefix(entry.Name(), ".") && path != proj.SrcDir {
			return filepath.SkipDir
		}
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(path), ".lua") {
			return nil
		}
		rel, err := filepath.Rel(proj.Dir, path)
		if err != nil {
			return err
		}
		return scan.checkFile(path, filepath.ToSlash(rel))
	})
	if err != nil {
		return err
	}
	scan.finish()
	return nil
}

type osValidation struct {
	minimum  control4os.Version
	required control4os.Version
	known    bool
	unknown  bool
	report   *validationOut
}

func (s *osValidation) checkFile(path, relative string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	calls, err := control4os.Calls(data, relative)
	if err != nil {
		s.report.Issues = append(s.report.Issues, validationIssue{Code: "lua_parse_error", Message: err.Error(), File: relative})
		return nil
	}
	for _, call := range calls {
		if call.Guarded || call.Ignored {
			continue
		}
		if err := s.checkCall(relative, call); err != nil {
			return err
		}
	}
	return nil
}

func (s *osValidation) checkCall(file string, call control4os.Call) error {
	since, err := c4api.Since(call.Name)
	if err != nil {
		return err
	}
	if since == "" {
		s.unknown = true
		s.report.Warnings = append(s.report.Warnings, validationIssue{
			Code: "os_version_unknown", File: file, Line: call.Line, Call: call.Name,
			Message: fmt.Sprintf("no introduction version is documented for %s", call.Name),
		})
		return nil
	}
	release, err := control4os.Parse(since)
	if err != nil {
		return err
	}
	if !s.known || release.Compare(s.required) > 0 {
		s.required = release
	}
	s.known = true
	if release.Compare(s.minimum) > 0 {
		s.report.Issues = append(s.report.Issues, validationIssue{
			Code: "api_requires_newer_os", File: file, Line: call.Line, Call: call.Name, Since: since,
			Message: fmt.Sprintf("%s requires OS %s; the oldest supported release is %s", call.Name, since, s.minimum),
		})
	}
	return nil
}

func (s *osValidation) finish() {
	if !s.known || s.unknown || len(s.report.Issues) != 0 {
		return
	}
	s.report.RequiredByCalls = s.required.String()
	if s.required.Compare(s.minimum) < 0 {
		s.report.Warnings = append(s.report.Warnings, validationIssue{
			Code:    "older_os_possible",
			Message: fmt.Sprintf("unguarded DriverWorks calls are available from OS %s, earlier than the declared minimum %s", s.required, s.minimum),
		})
	}
}
