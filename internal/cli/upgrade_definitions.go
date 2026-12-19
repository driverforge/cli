package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/driverforge/cli/internal/definitions"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/initdriver"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/internal/ui"
)

// resolveDefinitions finds a published definitions release. Variable so
// tests can run upgrade and init without the release store.
var resolveDefinitions = definitions.Resolve

// definitionsRow reports the definitions the project in the working
// directory pins, and offers to pin the latest. One release covers every
// Control4 OS, so the row says so: a new release isn't for a new OS.
func definitionsRow(ctx context.Context, out io.Writer) compRow {
	title := definitions.Title(definitions.Control4)
	r := compRow{name: title, detail: "covers every Control4 OS", current: "—", latest: "—"}
	proj, err := project.Locate(flagProjectDir)
	if err != nil {
		r.state, r.note = stateNA, "not in a driver project"
		return r
	}
	cfg, err := driverforgeconfig.Load(proj.Dir)
	if err != nil || !cfg.Initialised() {
		r.state, r.note = stateNA, "not set up — run `driverforge init`"
		return r
	}
	r.current = firstNonEmpty(cfg.DefinitionsVersion, "latest, unpinned")

	rctx, cancel := context.WithTimeout(ctx, versionHealthTimeout)
	defer cancel()
	rel, err := resolveDefinitions(rctx, definitions.Control4, "")
	var notPublished definitions.ErrNotPublished
	switch {
	case errors.As(err, &notPublished):
		r.state, r.note = stateNA, "none published yet"
		return r
	case err != nil:
		r.state, r.note = stateUnknown, "couldn't reach the release store"
		return r
	}
	r.latest = definitionsLabel(rel)
	if rel.Version == cfg.DefinitionsVersion {
		r.state, r.note = stateUpToDate, "up to date"
		return r
	}
	r.state, r.note, r.cmd = stateUpdate, "update available", "driverforge upgrade"
	target := rel.Version
	r.run = func(ctx context.Context) error {
		if _, err := pinDefinitions(ctx, out, proj, target, ""); err != nil {
			return err
		}
		fmt.Fprintf(out, "\n%s\n", ui.Success(fmt.Sprintf("Pinned %s %s.", title, target)))
		return nil
	}
	r.apply = func(ctx context.Context, opts upgradeApplyOptions) (upgradeChanges, error) {
		files, err := pinDefinitions(ctx, out, proj, target, opts.branch)
		return upgradeChanges{Files: files}, err
	}
	return r
}

// definitionsLabel is a version with its release date, e.g.
// "2026121501 (15 Dec 2026)".
func definitionsLabel(rel definitions.Release) string {
	if rel.ReleasedAt.IsZero() {
		return rel.Version
	}
	return fmt.Sprintf("%s (%s)", rel.Version, rel.ReleasedAt.Format("2 Jan 2006"))
}

// pinDefinitions records version in the project's config. It reads the
// config afresh: an SDK upgrade applied alongside it has already written it.
func pinDefinitions(ctx context.Context, out io.Writer, proj project.Project, version, branch string) ([]string, error) {
	cfg, err := driverforgeconfig.Load(proj.Dir)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return nil, fmt.Errorf("pinning definitions: %s is missing", driverforgeconfig.Path(proj.Dir))
	}
	updated := *cfg
	updated.DefinitionsVersion = version
	data, err := driverforgeconfig.Marshal(updated)
	if err != nil {
		return nil, err
	}
	change, ok, err := fileChange(proj.Dir, driverforgeconfig.Path(proj.Dir), data)
	if err != nil || !ok {
		return nil, err
	}
	if err := executeFileChanges(ctx, out, proj, branch, "", []initdriver.Change{change}); err != nil {
		return nil, err
	}
	return []string{change.RelPath}, nil
}

// initDefinitions is the definitions version init pins: the one the config
// already pins, or the latest published. Best effort: without one, the
// project uses the latest until `driverforge upgrade` pins it.
func initDefinitions(ctx context.Context, cfg *driverforgeconfig.Config) string {
	if cfg != nil && cfg.DefinitionsVersion != "" {
		return cfg.DefinitionsVersion
	}
	ctx, cancel := context.WithTimeout(ctx, definitionsTimeout)
	defer cancel()
	rel, err := resolveDefinitions(ctx, definitions.Control4, "")
	if err != nil {
		return ""
	}
	return rel.Version
}
