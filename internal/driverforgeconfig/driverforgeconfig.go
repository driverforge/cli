// Package driverforgeconfig reads and writes .driverforge/config.json, the
// committed record of a driver's template and Driverforge integration. Init
// records the linked project, SDK version, build targets and logger. The
// project reference is stored by slug and the API key stays in the driver.
package driverforgeconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/driverforge/cli/internal/clierr"
)

// Schema is the current config schema version, bumped on incompatible changes.
const Schema = 1

const (
	dirName  = ".driverforge"
	fileName = "config.json"
)

// Project is the linked Driverforge project reference, by slug (no UUIDs, no secrets).
// Name may lazily equal the slug until the real name is fetched from the graph.
type Project struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// Config is the on-disk .driverforge/config.json document. It records org/project by
// slug — UUIDs are an internal graph detail the CLI resolves on demand, so they
// aren't persisted here.
type Config struct {
	Template   *Template `json:"template,omitempty"`
	Schema     int       `json:"schema"`
	Org        string    `json:"org"` // organization slug
	Project    Project   `json:"project"`
	SDKVersion string    `json:"sdkVersion"`
	// DefinitionsVersion pins the platform definitions the driver checks and
	// fuzzing use (YYYYMMDDNN), so a new release can't change an unchanged
	// commit's results. Empty uses the latest.
	DefinitionsVersion string   `json:"definitionsVersion,omitempty"`
	SDKDir             string   `json:"sdkDir,omitempty"`
	BuildTargets       []string `json:"buildTargets"`
	Logger             string   `json:"logger,omitempty"`
	Entry              string   `json:"entry"`
	// Versioning is how driverforge bumps the driver.xml <version> ("date" or
	// "integer" — see internal/versioning), chosen during the init interview.
	Versioning string `json:"versioning,omitempty"`
	// Configurations attaches per-build-configuration defaults, keyed by
	// configuration name (the <name> in src/config.<name>.lua). It is a defaults
	// overlay, never a requirement: which configurations exist is decided by the
	// config.<name>.lua files alone, an entry here with no matching file is
	// inert, and flags always override (flag > config > authored source).
	Configurations map[string]Configuration `json:"configurations,omitempty"`
	// Checks tunes the driver checks every build runs.
	Checks *Checks `json:"checks,omitempty"`
}

// Checks tunes the driver checks every build runs.
type Checks struct {
	// Exclude are paths relative to the project root, with * and ** globs,
	// whose Lua the checks read but don't report findings in: vendored or
	// generated code the project doesn't own. A directory excludes
	// everything under it.
	Exclude []string `json:"exclude,omitempty"`
}

// Template records the source and inputs used to render a project.
type Template struct {
	Source    string         `json:"source"`
	Name      string         `json:"name"`
	Version   string         `json:"version"`
	Variables map[string]any `json:"variables"`
}

// Initialised reports whether init has set up the project. A scaffold can
// record its template before it is linked to Driverforge.
func (c *Config) Initialised() bool {
	return c != nil && (c.Template == nil || c.Org != "")
}

// Configuration is the defaults overlay for one named build configuration.
// Nil fields mean "no opinion" — the authored source or built-in default
// applies, so an empty entry changes nothing.
type Configuration struct {
	// Encrypt, when set, is the build's default script encryption (the
	// --encrypt tri-state): true always encrypts this configuration, false
	// never does, nil follows driver.xml as authored.
	Encrypt *bool `json:"encrypt,omitempty"`
	// Suffix, when false, opts this configuration out of the "-<name>" artifact
	// and " (<name>)" display-name suffixes so it builds the naked release
	// name — colliding (deliberately) with the default build's output path.
	// Nil/true keeps the suffixes.
	Suffix *bool `json:"suffix,omitempty"`
}

// Dir returns the .driverforge directory inside projectRoot.
func Dir(projectRoot string) string { return filepath.Join(projectRoot, dirName) }

// Path returns the .driverforge/config.json path inside projectRoot.
func Path(projectRoot string) string { return filepath.Join(Dir(projectRoot), fileName) }

// Load reads .driverforge/config.json. It returns (nil, nil) when the file is absent,
// so callers can treat "not initialised" distinctly from a read/parse error.
func Load(projectRoot string) (*Config, error) {
	data, err := os.ReadFile(Path(projectRoot))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		// The file is hand-editable and committed, so broken JSON (merge
		// conflict markers, trailing commas) is an anticipated condition.
		return nil, &clierr.UserError{
			Code:    clierr.CodeInvalidConfig,
			Title:   "Corrupt .driverforge/config.json",
			Message: "couldn't parse " + Path(projectRoot),
			Hint:    "fix the JSON (check for merge-conflict markers), or delete the file and re-run `driverforge init`",
			Err:     err,
		}
	}
	if c.DefinitionsVersion != "" && !definitionsVersionRe.MatchString(c.DefinitionsVersion) {
		return nil, clierr.WithCode(clierr.UserT("Invalid definitions version",
			fmt.Sprintf("definitionsVersion %q in %s isn't a definitions version", c.DefinitionsVersion, Path(projectRoot)),
			"use a version like 2026121601, or run `driverforge upgrade` to pin the latest"), clierr.CodeInvalidConfig)
	}
	return &c, nil
}

var definitionsVersionRe = regexp.MustCompile(`^20\d{6}\d{2}$`)

// WithTemplate adds provenance to a scaffolded config, preserving its other fields.
func WithTemplate(data []byte, template Template) ([]byte, error) {
	if data == nil {
		return Marshal(Config{Template: &template})
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		fields = make(map[string]json.RawMessage)
	}
	raw, err := json.Marshal(template)
	if err != nil {
		return nil, err
	}
	fields["template"] = raw
	fields["schema"] = json.RawMessage(strconv.Itoa(Schema))
	b, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Marshal renders config bytes (pretty-printed, trailing newline). It stamps the
// current Schema and normalises a nil BuildTargets to an empty array so the JSON
// is stable.
func Marshal(c Config) ([]byte, error) {
	c.Schema = Schema
	if c.BuildTargets == nil {
		c.BuildTargets = []string{}
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
