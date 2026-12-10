package skills

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const retiredCycle = "anvil-driver-dev-cycle"

func TestInstallResolvesRetiredSkillNameAndRecordsDigest(t *testing.T) {
	root := t.TempDir()
	result, err := Install(root, retiredCycle, "1.0.0", false)
	if err != nil || result.Name != devCycle {
		t.Fatalf("install = %+v, %v", result, err)
	}
	m, _, err := ownedMarker(root, devCycle)
	if err != nil || len(m.Hash) != 64 {
		t.Fatalf("install marker = %+v, %v", m, err)
	}
	digest, err := installedHash(result.Path)
	if err != nil || digest != m.Hash {
		t.Fatalf("installed digest = %q, %v", digest, err)
	}
}

func TestRetireChecksOwnershipBeforeMovingFiles(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, retiredCycle)
	if err := os.Mkdir(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(root, devCycle, "1.0.0", false); err != nil {
		t.Fatal(err)
	}
	if _, err := Retire(root, retiredCycle, true); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("retiring foreign directory: %v", err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("foreign install lost: %v", err)
	}
}

func TestRetireKeepsEditsAndRemovesOwnedLinks(t *testing.T) {
	for _, edited := range []bool{false, true} {
		name := "clean"
		if edited {
			name = "edited"
		}
		t.Run(name, func(t *testing.T) {
			root := legacySkillRoot(t)
			old := filepath.Join(root, retiredCycle)
			if edited {
				if err := os.WriteFile(filepath.Join(old, "SKILL.md"), []byte("local edit"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			result, err := Retire(root, retiredCycle, true)
			if err != nil || result.RemovedLink == "" {
				t.Fatalf("retire = %+v, %v", result, err)
			}
			if _, err := os.Stat(old); !os.IsNotExist(err) {
				t.Fatalf("old location should disappear: %v", err)
			}
			if edited {
				data, err := os.ReadFile(filepath.Join(result.Backup, "SKILL.md"))
				if err != nil || string(data) != "local edit" {
					t.Fatalf("backup = %q, %v", data, err)
				}
			} else if result.Backup != "" {
				t.Fatalf("unedited skill unexpectedly backed up: %s", result.Backup)
			}
		})
	}
}

func legacySkillRoot(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, ".agents", "skills")
	version := "0.8.5"
	files, err := embeddedFiles(retiredCycle, version)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(marker{Skill: retiredCycle, CLIVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	files[Marker] = data
	for rel, body := range files {
		p := filepath.Join(root, retiredCycle, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := LinkClaude(root, retiredCycle, false); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(root, devCycle, "1.0.0", false); err != nil {
		t.Fatal(err)
	}
	if _, err := LinkClaude(root, devCycle, false); err != nil {
		t.Fatal(err)
	}
	return root
}
