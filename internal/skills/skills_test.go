package skills

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const devCycle = "c4-controller"

func TestListReadsFrontmatter(t *testing.T) {
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, skill := range list {
		names = append(names, skill.Name)
		if !strings.Contains(skill.Description, "Control4 driver") {
			t.Errorf("%s description = %q", skill.Name, skill.Description)
		}
	}
	// Every c4- folder is a skill, listed under its folder's name; the
	// retired skill is embedded only so old installs are recognised.
	dirs, err := fs.Glob(content, "c4-*")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, dirs) {
		t.Fatalf("List() = %v, want %v", names, dirs)
	}
	for _, want := range []string{devCycle, "c4-pr-review", "c4-review-driver"} {
		if !slices.Contains(names, want) {
			t.Errorf("List() = %v, missing %s", names, want)
		}
	}
}

// shipped returns every current skill's name.
func shipped(t *testing.T) []string {
	t.Helper()
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, skill := range list {
		names = append(names, skill.Name)
	}
	return names
}

func TestEverySkillShipsAndLinksTheSharedRules(t *testing.T) {
	for _, name := range shipped(t) {
		files, err := Files(name, "1.2.3")
		if err != nil {
			t.Fatal(err)
		}
		if string(files[RulesPath]) != string(sharedRules) {
			t.Errorf("%s doesn't ship %s", name, RulesPath)
		}
		if !slices.Contains(markdownLinks(string(files["SKILL.md"])), RulesPath) {
			t.Errorf("%s/SKILL.md doesn't link %s", name, RulesPath)
		}
	}
	legacy, err := embeddedFiles("anvil-driver-dev-cycle", "dev")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := legacy[RulesPath]; ok {
		t.Error("the retired skill must keep exactly the files it shipped with")
	}
}

func TestFilesStampTheCLIVersion(t *testing.T) {
	for _, name := range shipped(t) {
		files, err := Files(name, "1.2.3")
		if err != nil {
			t.Fatal(err)
		}
		for rel, b := range files {
			if strings.Contains(string(b), versionPlaceholder) {
				t.Errorf("%s/%s still holds the version placeholder", name, rel)
			}
		}
		if !strings.Contains(string(files["SKILL.md"]), `driverforge-cli: "1.2.3"`) {
			t.Errorf("%s/SKILL.md frontmatter doesn't carry the CLI version", name)
		}
	}
}

func TestFilesLinkOnlyToFilesThatExist(t *testing.T) {
	for _, name := range shipped(t) {
		files, err := Files(name, "dev")
		if err != nil {
			t.Fatal(err)
		}
		for rel, b := range files {
			for _, link := range markdownLinks(string(b)) {
				if strings.Contains(link, "://") {
					continue
				}
				target := filepath.ToSlash(filepath.Join(filepath.Dir(rel), link))
				if _, ok := files[target]; !ok {
					t.Errorf("%s/%s links to %s, which the skill doesn't ship", name, rel, link)
				}
			}
		}
	}
}

// markdownLinks returns the targets of [text](target) links.
func markdownLinks(doc string) []string {
	var out []string
	for {
		i := strings.Index(doc, "](")
		if i < 0 {
			return out
		}
		doc = doc[i+2:]
		j := strings.IndexByte(doc, ')')
		if j < 0 {
			return out
		}
		out = append(out, doc[:j])
		doc = doc[j:]
	}
}

func TestInstallThenReinstall(t *testing.T) {
	root := t.TempDir()
	res, err := Install(root, devCycle, "1.0.0", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Action != Installed || res.Files < 2 {
		t.Fatalf("first install = %+v", res)
	}
	skill := filepath.Join(root, devCycle, "SKILL.md")
	if _, err := os.Stat(skill); err != nil {
		t.Fatal(err)
	}

	if res, err = Install(root, devCycle, "1.0.0", false); err != nil || res.Action != Unchanged {
		t.Fatalf("same install again = %+v, %v; want unchanged", res, err)
	}

	stale := filepath.Join(root, devCycle, "references", "removed.md")
	if err := os.WriteFile(stale, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res, err = Install(root, devCycle, "1.1.0", false); err != nil || res.Action != Updated {
		t.Fatalf("install from a newer CLI = %+v, %v; want updated", res, err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("a file the previous install didn't ship survived the update")
	}
	b, _ := os.ReadFile(skill)
	if !strings.Contains(string(b), `"1.1.0"`) {
		t.Error("the update didn't restamp the version")
	}
}

func TestInstallLeavesAForeignDirectoryAlone(t *testing.T) {
	root := t.TempDir()
	mine := filepath.Join(root, devCycle, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(mine), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte("someone else's"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(root, devCycle, "1.0.0", false); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("err = %v, want ErrNotOwned", err)
	}
	if b, _ := os.ReadFile(mine); string(b) != "someone else's" {
		t.Fatal("the foreign file was overwritten")
	}
	if res, err := Install(root, devCycle, "1.0.0", true); err != nil || res.Action != Updated {
		t.Fatalf("forced install = %+v, %v", res, err)
	}
}

func TestInstallUnknownSkill(t *testing.T) {
	if _, err := Install(t.TempDir(), "nope", "1.0.0", false); !errors.Is(err, ErrUnknown) {
		t.Fatalf("err = %v, want ErrUnknown", err)
	}
}

func TestInstalledInListsOnlyWhatInstallWrote(t *testing.T) {
	root := t.TempDir()
	if names, err := InstalledIn(filepath.Join(root, "missing")); err != nil || names != nil {
		t.Fatalf("missing root = %v, %v", names, err)
	}
	if _, err := Install(root, devCycle, "1.0.0", false); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "someone-elses"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A copied directory: the marker names another skill.
	if err := os.CopyFS(filepath.Join(root, "renamed"), os.DirFS(filepath.Join(root, devCycle))); err != nil {
		t.Fatal(err)
	}
	names, err := InstalledIn(root)
	if err != nil || len(names) != 1 || names[0] != devCycle {
		t.Fatalf("InstalledIn = %v, %v; want only %s", names, err, devCycle)
	}
}

func installForLink(t *testing.T, withClaude bool) (root, skillsDir string) {
	t.Helper()
	root = t.TempDir()
	if withClaude {
		if err := os.Mkdir(filepath.Join(root, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	skillsDir = filepath.Join(root, ".agents", "skills")
	if _, err := Install(skillsDir, devCycle, "1.0.0", false); err != nil {
		t.Fatal(err)
	}
	return root, skillsDir
}

func TestLinkClaudeCreatesRelativeLink(t *testing.T) {
	root, dir := installForLink(t, true)
	res, err := LinkClaude(dir, devCycle, false)
	if err != nil || res.Action != Installed || res.Path != ".claude/skills/"+devCycle {
		t.Fatalf("link = %+v, %v", res, err)
	}
	link := filepath.Join(root, ".claude", "skills", devCycle)
	if got, _ := os.Readlink(link); got != filepath.Join("..", "..", ".agents", "skills", devCycle) {
		t.Errorf("link target = %q", got)
	}
	if _, err := os.Stat(filepath.Join(link, "SKILL.md")); err != nil {
		t.Errorf("link doesn't resolve to the skill: %v", err)
	}
	if res, err = LinkClaude(dir, devCycle, false); err != nil || res.Action != Unchanged {
		t.Fatalf("second link = %+v, %v; want unchanged", res, err)
	}
}

func TestLinkClaudeNeverCreatesDotClaude(t *testing.T) {
	root, dir := installForLink(t, false)
	res, err := LinkClaude(dir, devCycle, false)
	if err != nil || res.Path != "" {
		t.Fatalf("link = %+v, %v; want nothing", res, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".claude")); !os.IsNotExist(err) {
		t.Error(".claude was created")
	}
}

func TestLinkClaudeRefusesAForeignDirectory(t *testing.T) {
	root, dir := installForLink(t, true)
	foreign := filepath.Join(root, ".claude", "skills", devCycle)
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LinkClaude(dir, devCycle, false); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("err = %v, want ErrNotOwned", err)
	}
	if fi, _ := os.Lstat(foreign); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("the foreign directory was replaced")
	}
	if res, err := LinkClaude(dir, devCycle, true); err != nil || res.Action != Updated {
		t.Fatalf("forced link = %+v, %v", res, err)
	}
	if fi, _ := os.Lstat(foreign); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("--force didn't replace it with a link")
	}
}
