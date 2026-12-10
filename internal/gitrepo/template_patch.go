package gitrepo

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Blob is a file in one side of a rendered template.
type Blob struct {
	Path       string
	Data       []byte
	Executable bool
}

// TemplatePatch builds a binary patch between two rendered trees. It adds the
// blobs to the target repository so git apply can resolve all merge bases even
// when the authored driver files never matched a template commit.
func TemplatePatch(ctx context.Context, root string, before, after []Blob) ([]byte, error) {
	temp, err := os.MkdirTemp("", "driverforge-template-index-")
	if err != nil {
		return nil, fmt.Errorf("template patch: %w", err)
	}
	defer os.RemoveAll(temp)
	oldTree, err := writeTemplateTree(ctx, root, filepath.Join(temp, "old"), before)
	if err != nil {
		return nil, err
	}
	newTree, err := writeTemplateTree(ctx, root, filepath.Join(temp, "new"), after)
	if err != nil {
		return nil, err
	}
	return templateGit(ctx, root, "", nil, "diff-tree", "-r", "-p", "--no-renames", "--binary",
		"--full-index", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/", oldTree, newTree)
}

func writeTemplateTree(ctx context.Context, root, index string, files []Blob) (string, error) {
	var entries bytes.Buffer
	for _, file := range files {
		hash, err := templateGit(ctx, root, "", file.Data, "hash-object", "-w", "--stdin")
		if err != nil {
			return "", err
		}
		mode := "100644"
		if file.Executable {
			mode = "100755"
		}
		fmt.Fprintf(&entries, "%s %s\t%s\x00", mode, strings.TrimSpace(string(hash)), file.Path)
	}
	if _, err := templateGit(ctx, root, index, entries.Bytes(), "update-index", "-z", "--index-info"); err != nil {
		return "", err
	}
	tree, err := templateGit(ctx, root, index, nil, "write-tree")
	return strings.TrimSpace(string(tree)), err
}

// ApplyTemplatePatch returns unmerged repository-relative paths if Git records
// conflicts. Other failures leave the caller to report git's error.
func ApplyTemplatePatch(ctx context.Context, root string, patch []byte) ([]string, error) {
	if len(patch) == 0 {
		return nil, nil
	}
	_, applyErr := templateGit(ctx, root, "", patch, "apply", "--3way", "--whitespace=nowarn")
	if applyErr == nil {
		return nil, nil
	}
	conflicts, err := templateGit(ctx, root, "", nil, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil || len(conflicts) == 0 {
		return nil, applyErr
	}
	return nulPaths(conflicts), nil
}

// ChangedPaths reports staged, unstaged and untracked paths in a worktree
// that was clean before the operation.
func ChangedPaths(ctx context.Context, root string) ([]string, error) {
	changes, err := templateGit(ctx, root, "", nil, "diff", "HEAD", "--name-only", "--no-renames", "-z")
	if err != nil {
		return nil, err
	}
	untracked, err := templateGit(ctx, root, "", nil, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	return append(nulPaths(changes), nulPaths(untracked)...), nil
}

func nulPaths(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
}

func templateGit(ctx context.Context, root, index string, input []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = root
	if index != "" {
		cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index)
	}
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("template patch: git %s: %s: %w", args[0], strings.TrimSpace(stderr.String()), err)
	}
	return out, nil
}
