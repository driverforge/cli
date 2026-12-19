package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/initdriver"
	"github.com/driverforge/cli/internal/luaignore"
	"github.com/driverforge/cli/internal/lualint"
	"github.com/driverforge/cli/internal/project"
)

// luaSource is one Lua file under the driver's source directory.
type luaSource struct {
	path     string // absolute
	relative string // slash-separated, relative to the project root
	data     []byte
	analysis lualint.File
	parseErr error
	sdk      bool // the embedded Driverforge SDK bundle
	excluded bool // matched by checks.exclude
	ignores  *luaignore.Set
}

// owned reports whether validate reports findings in the file: it is
// neither the SDK nor excluded.
func (s *luaSource) owned() bool { return !s.sdk && !s.excluded }

// luaProgram is every Lua file any build of the driver can include, analysed
// once per validate run.
type luaProgram struct {
	files      []*luaSource
	parseErr   bool
	exclusions *exclusions
}

// walkLua calls fn for each Lua file under the source directory, skipping
// hidden directories.
func walkLua(proj project.Project, fn func(path, relative string) error) error {
	return filepath.WalkDir(proj.SrcDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && path != proj.SrcDir && strings.HasPrefix(entry.Name(), ".") {
			return filepath.SkipDir
		}
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(path), ".lua") {
			return nil
		}
		rel, err := filepath.Rel(proj.Dir, path)
		if err != nil {
			return err
		}
		return fn(path, filepath.ToSlash(rel))
	})
}

func loadLuaProgram(proj project.Project, cfg *driverforgeconfig.Config) (*luaProgram, error) {
	bundle := filepath.Clean(initdriver.VendorBundlePath(proj.SrcDir, cfg.SDKDir))
	excluded, err := loadExclusions(cfg)
	if err != nil {
		return nil, err
	}
	program := &luaProgram{exclusions: excluded}
	err = walkLua(proj, func(path, relative string) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		source := &luaSource{path: path, relative: relative, data: data, sdk: filepath.Clean(path) == bundle,
			ignores: luaignore.Parse(data)}
		source.excluded = !source.sdk && excluded.match(relative)
		source.analysis, source.parseErr = lualint.Analyze(data, relative)
		program.parseErr = program.parseErr || source.parseErr != nil
		program.files = append(program.files, source)
		return nil
	})
	return program, err
}

// mentions reports whether any file names value as a string, field or global.
func (p *luaProgram) mentions(value string) bool {
	for _, file := range p.files {
		if file.analysis.Mentions[value] {
			return true
		}
	}
	return false
}

// handles reports whether the Lua names a driver.xml command or conditional,
// as written or in the forms common dispatch tables key it by: spaces as
// underscores (EX_CMD.Do_Thing), or ToFunctionName's PascalCase
// (ON_ACTION.GetAuthLink for GET_AUTH_LINK).
func (p *luaProgram) handles(name string) bool {
	for _, candidate := range []string{name, spacesToUnderscores.ReplaceAllString(name, "_"), toFunctionName(name)} {
		if p.mentions(candidate) {
			return true
		}
	}
	return false
}

var (
	spacesToUnderscores = regexp.MustCompile(`\s+`)
	wordStart           = regexp.MustCompile(`[^A-Za-z0-9][a-z]`)
)

// toFunctionName mirrors the ToFunctionName helper in Control4 driver
// templates: lower-case, capitalise each word, then drop _, - and spaces.
func toFunctionName(name string) string {
	s := wordStart.ReplaceAllStringFunc(" "+strings.ToLower(name), strings.ToUpper)[1:]
	return strings.NewReplacer("_", "", "-", "", " ", "").Replace(s)
}

func (p *luaProgram) definesGlobal(name string) bool {
	for _, file := range p.files {
		if file.analysis.GlobalWrites[name] {
			return true
		}
	}
	return false
}

// reportParseErrors adds one issue per file that doesn't parse.
func (p *luaProgram) reportParseErrors(report *validationOut) {
	for _, file := range p.files {
		if file.parseErr != nil {
			report.addIssue(validationIssue{Code: "lua_parse_error", Message: file.parseErr.Error(), File: file.relative})
		}
	}
}
