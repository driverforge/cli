package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/gitrepo"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/internal/scaffold"
)

func TestTemplateUpgradeMergesAuthoredChangesAndPreservesSeeds(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		name := "clean merge"
		if conflict {
			name = "conflict"
		}
		t.Run(name, func(t *testing.T) {
			dir, src, meta, latest := templateUpgradeFixture(t, conflict)
			result := exerciseTemplateUpgrade(t, dir, src, meta, latest, conflict)
			assertTemplateUpgrade(t, dir, latest.Version, result, conflict)
		})
	}
}

func templateUpgradeFixture(t *testing.T, conflict bool) (string, scaffold.Source, driverforgeconfig.Template, scaffold.Template) {
	t.Helper()
	sourceDir := t.TempDir()
	writeTemplateFixture(t, sourceDir, "template.json", `{"files":{"seed.txt":{"writeOnce":true}}}`)
	writeTemplateFixture(t, sourceDir, "seed.txt", "old seed")
	writeTemplateFixture(t, sourceDir, "layout.txt", "old\n1\n2\n3\n4\n5\nbase\n")
	gitCommitAll(t, sourceDir)
	src, err := scaffold.ParseSource("file://" + sourceDir)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := scaffold.Fetch(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}

	dir := plainDriver(t)
	body := "old\n1\n2\n3\n4\n5\nauthored\n"
	if conflict {
		body = "local\n1\n2\n3\n4\n5\nbase\n"
	}
	writeTemplateFixture(t, dir, "layout.txt", body)
	writeTemplateFixture(t, dir, "seed.txt", "authored seed")
	meta := driverforgeconfig.Template{Source: src.Repository(), Name: ".", Version: initial.Version, Variables: map[string]any{}}
	data, err := driverforgeconfig.WithTemplate(nil, meta)
	if err != nil {
		t.Fatal(err)
	}
	writeTemplateFixture(t, dir, ".driverforge/config.json", string(data))
	gitCommitAll(t, dir)

	latest := nextTemplateRevision(t, src, sourceDir)
	return dir, src, meta, latest
}

func nextTemplateRevision(t *testing.T, src scaffold.Source, sourceDir string) scaffold.Template {
	t.Helper()
	writeTemplateFixture(t, sourceDir, "seed.txt", "new seed")
	writeTemplateFixture(t, sourceDir, "layout.txt", "new\n1\n2\n3\n4\n5\nbase\n")
	writeTemplateFixture(t, sourceDir, "added.txt", "added")
	cmd := exec.Command("git", "-C", sourceDir, "add", "-A")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	cmd = exec.Command("git", "-C", sourceDir, "commit", "-qm", "template upgrade")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	repo, err := scaffold.Fetch(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := repo.Select(".")
	if err != nil {
		t.Fatal(err)
	}
	return latest
}

func exerciseTemplateUpgrade(t *testing.T, dir string, src scaffold.Source, meta driverforgeconfig.Template, latest scaffold.Template, conflict bool) upgradeChanges {
	t.Helper()

	proj := project.Project{Dir: dir}
	writeTemplateFixture(t, dir, "dirty.txt", "untracked")
	if _, err := runTemplateUpgrade(t.Context(), proj, meta, src, latest, upgradeApplyOptions{}, ""); !clierr.IsUser(err) {
		t.Fatalf("dirty tree upgrade: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "dirty.txt")); err != nil {
		t.Fatal(err)
	}
	var result upgradeChanges
	if conflict {
		t.Setenv("DRIVERFORGE_CREDENTIALS_BACKEND", "file")
		t.Setenv("DRIVERFORGE_OUTPUT", "json")
		stdout, _, exit := run(t, dir, "upgrade", "--apply", "template", "--branch", "upgrade-template")
		if exit != 0 {
			t.Fatalf("upgrade exit = %d: %s", exit, stdout)
		}
		doc := decode(t, stdout)
		for _, file := range doc["changed_files"].([]any) {
			result.Files = append(result.Files, file.(string))
		}
		for _, file := range doc["conflicts"].([]any) {
			result.Conflicts = append(result.Conflicts, file.(string))
		}
	} else {
		var err error
		result, err = runTemplateUpgrade(t.Context(), proj, meta, src, latest, upgradeApplyOptions{branch: "upgrade-template"}, "Update template")
		if err != nil {
			t.Fatal(err)
		}
	}
	if branch := gitrepo.CurrentBranch(t.Context(), dir); branch != "upgrade-template" {
		t.Errorf("upgrade branch = %q", branch)
	}
	return result
}

func assertTemplateUpgrade(t *testing.T, dir, version string, result upgradeChanges, conflict bool) {
	t.Helper()
	if !slices.Contains(result.Files, "added.txt") || slices.Contains(result.Files, "seed.txt") {
		t.Fatalf("changed files = %v", result.Files)
	}
	got, err := os.ReadFile(filepath.Join(dir, "layout.txt"))
	if err != nil {
		t.Fatal(err)
	}
	seed, err := os.ReadFile(filepath.Join(dir, "seed.txt"))
	if err != nil || string(seed) != "authored seed" {
		t.Fatalf("seed = %q, %v", seed, err)
	}
	if conflict {
		if !slices.Equal(result.Conflicts, []string{"layout.txt"}) || !strings.Contains(string(got), "<<<<<<<") {
			t.Fatalf("conflicts = %v, body = %q", result.Conflicts, got)
		}
	} else {
		clean, err := gitrepo.IsClean(t.Context(), dir)
		if err != nil || !clean || len(result.Conflicts) != 0 || string(got) != "new\n1\n2\n3\n4\n5\nauthored\n" {
			t.Fatalf("merge = %q, conflicts = %v, clean = %v, error = %v", got, result.Conflicts, clean, err)
		}
	}
	cfg, err := driverforgeconfig.Load(dir)
	if err != nil || cfg == nil || cfg.Template == nil || cfg.Template.Version != version {
		t.Fatalf("upgraded config = %+v, %v", cfg, err)
	}
}
func writeTemplateFixture(t *testing.T, dir, name, text string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
