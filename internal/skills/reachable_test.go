package skills

import (
	"path"
	"testing"
)

// TestEveryFileIsReachable checks that an agent starting at SKILL.md can find
// every file a skill ships, by following links: a reference nothing links to
// is never read.
func TestEveryFileIsReachable(t *testing.T) {
	for _, name := range shipped(t) {
		files, err := Files(name, "dev")
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{"SKILL.md": true}
		queue := []string{"SKILL.md"}
		for len(queue) > 0 {
			rel := queue[0]
			queue = queue[1:]
			for _, link := range markdownLinks(string(files[rel])) {
				target := path.Join(path.Dir(rel), link)
				if _, ok := files[target]; ok && !seen[target] {
					seen[target] = true
					queue = append(queue, target)
				}
			}
		}
		for rel := range files {
			if !seen[rel] {
				t.Errorf("%s/%s is shipped but nothing links to it", name, rel)
			}
		}
	}
}
