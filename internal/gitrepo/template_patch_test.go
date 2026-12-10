package gitrepo

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestTemplatePatchPreservesBinaryAndExecutableMode(t *testing.T) {
	gitOrSkip(t)
	ctx, root := t.Context(), t.TempDir()
	mustGit := func(args ...string) {
		t.Helper()
		if out, err := run(ctx, root, args...); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	before := []Blob{{Path: "old.bin", Data: []byte{0, 1}}}
	after := []Blob{{Path: "bin/tool", Data: []byte{0, 2}, Executable: true}}
	mustGit("init")
	if err := os.WriteFile(filepath.Join(root, "old.bin"), before[0].Data, 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit("add", "--", "old.bin")
	mustGit("-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "original")
	patch, err := TemplatePatch(ctx, root, before, after)
	if err != nil || len(patch) == 0 {
		t.Fatalf("patch = %q, %v", patch, err)
	}
	conflicts, err := ApplyTemplatePatch(ctx, root, patch)
	if err != nil || len(conflicts) != 0 {
		t.Fatalf("conflicts = %v, %v", conflicts, err)
	}
	files, err := ChangedPaths(ctx, root)
	if err != nil || !slices.Equal(files, []string{"bin/tool", "old.bin"}) {
		t.Fatalf("changed paths = %v, %v", files, err)
	}
	body, err := os.ReadFile(filepath.Join(root, "bin/tool"))
	if err != nil || !slices.Equal(body, after[0].Data) {
		t.Fatalf("binary data = %v, %v", body, err)
	}
	if info, err := os.Stat(filepath.Join(root, "bin/tool")); err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("executable file = %v, %v", info, err)
	}
}

func TestTemplatePatchNoChanges(t *testing.T) {
	gitOrSkip(t)
	ctx, root := t.Context(), t.TempDir()
	if out, err := run(ctx, root, "init"); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	patch, err := TemplatePatch(ctx, root, nil, nil)
	if err != nil || len(patch) != 0 {
		t.Fatalf("patch = %q, %v", patch, err)
	}
	if conflicts, err := ApplyTemplatePatch(ctx, root, patch); err != nil || len(conflicts) != 0 {
		t.Fatalf("conflicts = %v, %v", conflicts, err)
	}
}
