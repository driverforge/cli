package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/driverforge/cli/internal/skills"
)

func TestUpgradedSkillsRunsNewExecutableWithSelectedLocation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell")
	}
	root := t.TempDir()
	binary := filepath.Join(root, "driverforge")
	const shim = `#!/bin/sh
test "$DRIVERFORGE_OUTPUT" = json || exit 10
test "$1 $2 $3 $4" = "--no-update-check skills update --path" || exit 11
test "$5" = "$DF_SKILL_TEST_ROOT" || exit 12
test "$6" = "--link-managed" || exit 13
printf '%s\n' 'child progress' >&2
printf '%s\n' '{"cli_version":"9.9.9","skills":[{"name":"c4-controller","action":"updated"}],"changed_files":["new-cli/SKILL.md"]}'
`
	if err := os.WriteFile(binary, []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DF_SKILL_TEST_ROOT", root)
	var progress bytes.Buffer
	changes, err := runUpgradedSkills(t.Context(), &progress, binary, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes.Skills) != 1 || changes.Skills[0].Name != "c4-controller" {
		t.Fatalf("child updates = %+v", changes.Skills)
	}
	if len(changes.Files) != 1 || changes.Files[0] != "new-cli/SKILL.md" {
		t.Fatalf("child files = %v", changes.Files)
	}
	if !strings.Contains(progress.String(), "child progress") {
		t.Fatalf("child progress not forwarded: %q", progress.String())
	}
}

func TestUpgradeApplySkillsReportsEachInstall(t *testing.T) {
	repo, _ := skillsUpdateEnv(t)
	t.Setenv("DRIVERFORGE_CREDENTIALS_BACKEND", "file")
	stdout, _, code := run(t, repo, "upgrade", "--apply", "skills")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stdout)
	}
	doc := decode(t, stdout)
	if len(doc["components"].([]any)) != 2 || len(doc["skills"].([]any)) != 2 || len(doc["changed_files"].([]any)) < 2 {
		t.Fatalf("upgrade result = %v", doc)
	}
	stdout, _, code = run(t, repo, "upgrade", "--apply", "skills")
	if code != 0 || len(decode(t, stdout)["changed_files"].([]any)) != 0 {
		t.Fatalf("repeated upgrade exit %d: %s", code, stdout)
	}
}

func TestSkillUpgradeReportsRetirementAcrossBothEntrypoints(t *testing.T) {
	commands := [][]string{{"upgrade", "--apply", "skills"}, {"skills", "update", "anvil-driver-dev-cycle"}}
	for _, args := range commands {
		t.Run(args[0], func(t *testing.T) {
			repo, _ := skillsUpdateEnv(t)
			t.Setenv("DRIVERFORGE_CREDENTIALS_BACKEND", "file")
			legacy := filepath.Join(repo, ".agents", "skills", "anvil-driver-dev-cycle")
			writeTemplateFixture(t, legacy, skills.Marker, `{"skill":"anvil-driver-dev-cycle","cli_version":"0.0.1"}`)
			writeTemplateFixture(t, legacy, "SKILL.md", "local edits")
			out, _, code := run(t, repo, args...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, out)
			}
			entries := decode(t, out)["skills"].([]any)
			for _, raw := range entries {
				entry := raw.(map[string]any)
				if entry["replaces"] != "anvil-driver-dev-cycle" {
					continue
				}
				if entry["name"] != "c4-controller" || entry["action"] != "replaced" {
					t.Fatalf("replacement = %v", entry)
				}
				body, err := os.ReadFile(filepath.Join(entry["backup"].(string), "SKILL.md"))
				if err != nil || string(body) != "local edits" {
					t.Fatalf("edit backup = %q, %v", body, err)
				}
				return
			}
			t.Fatalf("retirement missing from %v", entries)
		})
	}
}
