package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/gitrepo"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/internal/scaffold"
	"github.com/driverforge/cli/internal/ui"
)

type upgradeChanges struct {
	Files     []string          `json:"changed_files"`
	Conflicts []string          `json:"conflicts"`
	Skills    []skillInstallOut `json:"-"`
}

func templateRow(ctx context.Context, out io.Writer) compRow {
	r := compRow{name: "Template", current: "—", latest: "—"}
	proj, err := project.Locate(flagProjectDir)
	if err != nil {
		r.state, r.note = stateNA, "not in a driver project"
		return r
	}
	cfg, err := driverforgeconfig.Load(proj.Dir)
	if err != nil {
		r.state, r.note = stateUnknown, "couldn't read project config"
		return r
	}
	if cfg == nil || cfg.Template == nil {
		r.state, r.note = stateNA, "no template recorded"
		return r
	}
	meta := *cfg.Template
	r.current, r.detail = meta.Version, meta.Name
	src, err := scaffold.ParseSource(meta.Source)
	if err != nil {
		r.state, r.note = stateUnknown, "invalid template source"
		return r
	}
	repo, err := scaffold.Fetch(ctx, src)
	if err != nil {
		r.state, r.note = stateUnknown, "couldn't fetch the template repository"
		return r
	}
	latest, err := repo.Select(meta.Name)
	if err != nil {
		r.state, r.note = stateUnknown, "couldn't select the recorded template"
		return r
	}
	r.latest = latest.Version
	if r.latest == r.current {
		r.state, r.note = stateUpToDate, "up to date"
		return r
	}
	if !treeClean(ctx, proj.Dir) || !gitrepo.HasCommits(ctx, proj.Dir) {
		r.state, r.note = stateBlocked, "commit or stash changes to upgrade the template"
		return r
	}
	r.state, r.note, r.cmd = stateUpdate, "update available", "driverforge upgrade --apply template"
	r.run = func(ctx context.Context) error {
		branch, message, err := branchIntent(ctx, out, proj.Dir, "driverforge-template-"+latest.Version, "chore: update driver template")
		if err != nil {
			return err
		}
		result, err := runTemplateUpgrade(ctx, proj, meta, src, latest, upgradeApplyOptions{branch: branch}, message)
		if len(result.Conflicts) > 0 {
			fmt.Fprintln(out, "Template conflicts: "+strings.Join(result.Conflicts, ", "))
		} else if err == nil {
			fmt.Fprintln(out, ui.Success("Updated driver template to "+latest.Version))
		}
		return err
	}
	r.apply = func(ctx context.Context, opts upgradeApplyOptions) (upgradeChanges, error) {
		return runTemplateUpgrade(ctx, proj, meta, src, latest, opts, "")
	}
	return r
}

func runTemplateUpgrade(ctx context.Context, proj project.Project, meta driverforgeconfig.Template, src scaffold.Source, latest scaffold.Template, opts upgradeApplyOptions, message string) (upgradeChanges, error) {
	result := upgradeChanges{Files: []string{}, Conflicts: []string{}}
	root, ok := gitrepo.Root(ctx, proj.Dir)
	if !ok || !gitrepo.HasCommits(ctx, root) {
		return result, clierr.WithCode(clierr.User("the template upgrade needs a git commit", "commit the project before upgrading its template"), codeUsage)
	}
	if !opts.inBatch {
		if err := requireTemplateCleanTree(ctx, root); err != nil {
			return result, err
		}
	}
	patch, data, err := prepareTemplateUpgrade(ctx, root, proj.Dir, meta, src, latest)
	if err != nil {
		return result, err
	}

	if !opts.inBatch {
		if err := requireTemplateCleanTree(ctx, root); err != nil {
			return result, err
		}
	}
	if err := upgradeBranch(ctx, root, opts.branch); err != nil {
		return result, err
	}
	conflicts, err := gitrepo.ApplyTemplatePatch(ctx, root, patch)
	if err != nil {
		return result, clierr.WithCode(clierr.Wrap(err, "couldn't apply the template changes", "review git's diagnostics and check the working tree before retrying"), codeFailed)
	}
	if len(conflicts) > 0 {
		result.Conflicts = conflicts
	}
	if err := os.WriteFile(driverforgeconfig.Path(proj.Dir), data, 0o644); err != nil {
		return result, err
	}
	files, err := gitrepo.ChangedPaths(ctx, root)
	if err != nil {
		return result, err
	}
	result.Files = append(result.Files, files...)
	if len(conflicts) == 0 && opts.branch != "" && message != "" {
		if err := gitrepo.Commit(ctx, root, message, files); err != nil {
			return result, err
		}
	}
	return result, nil
}

func prepareTemplateUpgrade(ctx context.Context, root, dir string, meta driverforgeconfig.Template, src scaffold.Source, latest scaffold.Template) ([]byte, []byte, error) {
	projectDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, nil, err
	}
	prefix, err := filepath.Rel(root, projectDir)
	if err != nil {
		return nil, nil, err
	}

	src.Ref = meta.Version
	repo, err := scaffold.Fetch(ctx, src)
	if err != nil {
		return nil, nil, err
	}
	if repo.Version != meta.Version {
		return nil, nil, clierr.WithCode(clierr.User("the recorded template revision has moved", "restore the original template revision before attempting an upgrade"), codeFailed)
	}
	previous, err := repo.Select(meta.Name)
	if err != nil {
		return nil, nil, err
	}
	before, _, err := renderUpgradeTemplate(previous, meta.Variables)
	if err != nil {
		return nil, nil, templateUpgradeRenderError(err)
	}
	after, nextVars, err := renderUpgradeTemplate(latest, meta.Variables)
	if err != nil {
		return nil, nil, templateUpgradeRenderError(err)
	}
	patch, err := gitrepo.TemplatePatch(ctx, root, templateBlobs(before, after, prefix), templateBlobs(after, before, prefix))
	if err != nil {
		return nil, nil, err
	}

	configPath := driverforgeconfig.Path(dir)
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, nil, err
	}
	meta.Version, meta.Variables = latest.Version, nextVars
	data, err = driverforgeconfig.WithTemplate(data, meta)
	if err != nil {
		return nil, nil, err
	}
	return patch, data, nil
}

func requireTemplateCleanTree(ctx context.Context, root string) error {
	clean, err := gitrepo.IsClean(ctx, root)
	if err != nil {
		return clierr.WithCode(clierr.Wrap(err, "couldn't check the git working tree", "check git status before upgrading the template"), codeFailed)
	}
	if !clean {
		return clierr.WithCode(clierr.User("the template upgrade needs a clean git working tree", "commit or stash your changes before upgrading"), codeFailed)
	}
	return nil
}

func templateUpgradeRenderError(err error) error {
	return clierr.WithCode(clierr.Wrap(err, "couldn't render the recorded template answers", "check the variables in .driverforge/config.json against the template"), codeFailed)
}

func renderUpgradeTemplate(tmpl scaffold.Template, recorded map[string]any) ([]scaffold.File, map[string]any, error) {
	builtins := make(map[string]string)
	supplied := make(map[string]any)
	for key, value := range recorded {
		if _, ok := tmpl.Manifest.Variables[key]; ok {
			supplied[key] = value
			continue
		}
		switch key {
		case "name", "slug", "id", "title", "year":
			if text, ok := value.(string); ok {
				builtins[key] = text
			}
		}
	}
	vars, missing, err := scaffold.Resolve(tmpl.Manifest, builtins, supplied, nil)
	if err != nil {
		return nil, nil, err
	}
	if len(missing) > 0 {
		return nil, nil, fmt.Errorf("missing template answers: %s", strings.Join(missing, ", "))
	}
	files, err := scaffold.Render(tmpl.Files, tmpl.Manifest.Files, vars)
	return files, vars, err
}

func templateBlobs(files, other []scaffold.File, prefix string) []gitrepo.Blob {
	protected := make(map[string]bool)
	for _, f := range other {
		if f.WriteOnce {
			protected[f.Path] = true
		}
	}
	blobs := make([]gitrepo.Blob, 0, len(files))
	configPath := filepath.ToSlash(driverforgeconfig.Path(""))
	for _, f := range files {
		if f.WriteOnce || protected[f.Path] || strings.EqualFold(f.Path, configPath) {
			continue
		}
		blobs = append(blobs, gitrepo.Blob{
			Path: path.Join(filepath.ToSlash(prefix), f.Path), Data: f.Data, Executable: f.Mode&0o111 != 0,
		})
	}
	return blobs
}
