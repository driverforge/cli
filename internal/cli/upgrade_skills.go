package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/driverforge/cli/internal/buildinfo"
	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/skills"
)

func skillsRows(ctx context.Context, out io.Writer, afterCLIUpgrade bool) []compRow {
	roots, err := updateRoots(ctx, false, "")
	if err != nil {
		return []compRow{{name: "Skills", current: "—", latest: "—", state: stateUnknown, note: "couldn't locate skills directories"}}
	}
	var rows []compRow
	for _, root := range roots {
		installed, err := skills.InstalledIn(root)
		if err != nil {
			rows = append(rows, compRow{name: "Skills", detail: root, current: "—", latest: "—", state: stateUnknown, note: "couldn't read skills directory"})
			continue
		}
		if len(installed) == 0 {
			continue
		}
		r := compRow{name: "Skills", detail: root, skillRoot: root, current: "—", latest: firstNonEmpty(buildinfo.Version, "dev"), state: stateUpToDate, note: "up to date"}
		for _, name := range installed {
			version, err := skills.InstalledVersion(root, name)
			if err != nil {
				r.state, r.note = stateUnknown, "couldn't read install marker"
				break
			}
			switch {
			case r.current == "—":
				r.current = version
			case r.current != version:
				r.current = "mixed"
			}
			if version != buildinfo.Version || skills.Replacement(name) != name {
				r.state, r.note, r.cmd = stateUpdate, "update available", "driverforge upgrade --apply skills"
			}
		}
		if r.state == stateUpToDate && afterCLIUpgrade {
			r.state, r.note = stateUpdate, "refresh after the CLI upgrade"
		}
		if r.state == stateUpdate {
			r.apply = func(ctx context.Context, opts upgradeApplyOptions) (upgradeChanges, error) {
				if opts.binary != "" {
					return runUpgradedSkills(ctx, out, opts.binary, root)
				}
				return upgradeSkillsIn(out, root, installed, true)
			}
			r.run = func(ctx context.Context) error {
				_, err := r.apply(ctx, upgradeApplyOptions{})
				return err
			}
		}
		rows = append(rows, r)
	}
	return rows
}

func upgradeSkillsIn(out io.Writer, root string, installed []string, link bool) (upgradeChanges, error) {
	var result upgradeChanges
	seen := make(map[string]bool)
	for _, name := range installed {
		next := skills.Replacement(name)
		if seen[next] {
			continue
		}
		seen[next] = true
		paths := []string{filepath.Join(root, name), filepath.Join(root, next)}
		if link {
			linkRoot := filepath.Join(filepath.Dir(filepath.Dir(root)), ".claude", "skills")
			paths = append(paths, filepath.Join(linkRoot, name), filepath.Join(linkRoot, next))
		}
		before, err := skillFileState(paths)
		if err != nil {
			return result, err
		}
		entry, ok, err := updateOne(out, root, name, link)
		if err != nil {
			return result, err
		}
		if !ok {
			continue
		}
		result.Skills = append(result.Skills, entry)
		if entry.Backup != "" {
			paths = append(paths, entry.Backup)
		}
		after, err := skillFileState(paths)
		if err != nil {
			return result, err
		}
		result.Files = append(result.Files, changedSkillFiles(before, after)...)
	}
	return result, nil
}

func skillFileState(paths []string) (map[string][32]byte, error) {
	state := make(map[string][32]byte)
	for _, root := range paths {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if path == root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || entry.IsDir() {
				return err
			}
			state[path], err = skillEntryHash(path, entry.Type())
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("skills: reading changed files: %w", err)
		}
	}
	return state, nil
}

func skillEntryHash(path string, mode fs.FileMode) ([32]byte, error) {
	if mode&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		return sha256.Sum256([]byte("symlink:" + target)), err
	}
	if !mode.IsRegular() {
		return sha256.Sum256([]byte(mode.String())), nil
	}
	data, err := os.ReadFile(path)
	return sha256.Sum256(data), err
}

func changedSkillFiles(before, after map[string][32]byte) []string {
	var changed []string
	for path, digest := range before {
		if current, ok := after[path]; !ok || current != digest {
			changed = append(changed, path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}

// runUpgradedSkills runs the update with the embedded skills from the
// executable just installed by the CLI row.
func runUpgradedSkills(ctx context.Context, out io.Writer, binary, root string) (upgradeChanges, error) {
	cmd := exec.CommandContext(ctx, binary, "--no-update-check", "skills", "update", "--path", root, "--link-managed")
	cmd.Env = append(os.Environ(), "DRIVERFORGE_OUTPUT=json")
	var progress bytes.Buffer
	cmd.Stderr = &progress
	raw, err := cmd.Output()
	relayUpgradeProgress(out, progress.String())
	if err != nil {
		return upgradeChanges{}, clierr.WithCode(clierr.Wrap(err, "the upgraded CLI couldn't update the installed skills", "run driverforge upgrade --apply skills with the upgraded binary"), codeFailed)
	}
	var result skillsUpdateOut
	if err := json.Unmarshal(raw, &result); err != nil {
		return upgradeChanges{}, clierr.WithCode(clierr.Wrap(err, "couldn't read the upgraded CLI's skills result", "check the installed skills with driverforge upgrade"), codeFailed)
	}
	return upgradeChanges{Files: result.ChangedFiles, Skills: result.Skills}, nil
}

func relayUpgradeProgress(out io.Writer, lines string) {
	for _, line := range strings.Split(strings.TrimSpace(lines), "\n") {
		if line == "" {
			continue
		}
		var event struct {
			Progress progressLine `json:"progress"`
		}
		if json.Unmarshal([]byte(line), &event) == nil && event.Progress.Message != "" {
			if writer, ok := out.(*progressWriter); ok {
				writer.mu.Lock()
				writer.writeLocked(event.Progress.Status, event.Progress.Message)
				writer.mu.Unlock()
				continue
			}
			line = event.Progress.Message
		}
		fmt.Fprintln(out, line)
	}
}
