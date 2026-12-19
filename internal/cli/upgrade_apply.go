package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/definitions"
	"github.com/driverforge/cli/internal/gitrepo"
)

type upgradeApplyOptions struct {
	branch  string
	binary  string
	inBatch bool
}

type upgradeApplied struct {
	Components []componentOut    `json:"components"`
	Skills     []skillInstallOut `json:"skills,omitempty"`
	upgradeChanges
}

// applyUpgrades checks only explicitly selected components. The CLI runs
// first. The project rows run together before skills can modify the worktree.
func applyUpgrades(ctx context.Context, out io.Writer, names []string, branch string) (upgradeApplied, error) {
	result := upgradeApplied{Components: []componentOut{}, upgradeChanges: upgradeChanges{Files: []string{}, Conflicts: []string{}}}
	wanted := make(map[string]bool)
	for _, name := range names {
		name = strings.TrimSpace(name)
		switch name {
		case "cli", "agent", "sdk", "definitions", "template", "skills":
			wanted[name] = true
		default:
			return result, clierr.WithCode(clierr.User(fmt.Sprintf("unknown upgrade component %q", name), "pass cli, agent, sdk, definitions, template, or skills to --apply"), codeUsage)
		}
	}

	builders := []struct {
		id    string
		build func(context.Context, io.Writer) compRow
	}{
		{"cli", cliRow}, {"agent", agentRow}, {"sdk", sdkRow}, {"definitions", definitionsRow}, {"template", templateRow},
	}
	var rows []compRow
	var nextBinary string
	for _, builder := range builders {
		if !wanted[builder.id] {
			continue
		}
		row := builder.build(ctx, out)
		rows = append(rows, row)
		if row.binary != "" {
			nextBinary = row.binary
		}
		if row.state != stateUpToDate && (row.state != stateUpdate || row.apply == nil) {
			hint := row.cmd
			if hint == "" {
				hint = "check the component status with driverforge upgrade"
			}
			return result, clierr.WithCode(clierr.User(row.name+" cannot be upgraded: "+row.note, hint), codeFailed)
		}
	}
	if wanted["skills"] {
		skillRows := skillsRows(ctx, out, nextBinary != "")
		if len(skillRows) == 0 {
			return result, clierr.WithCode(clierr.User("no skills installed by driverforge", "run driverforge skills install"), codeSkillNotInstalled)
		}
		for _, row := range skillRows {
			if row.state == stateUnknown {
				return result, clierr.WithCode(clierr.User("couldn't check installed skills", row.note), codeFailed)
			}
		}
		rows = append(rows, skillRows...)
	}

	result.Components = upgradeReport(rows).Components
	opts := upgradeApplyOptions{branch: branch}
	for _, row := range rows {
		if row.state == stateUpToDate {
			continue
		}
		changes, err := row.apply(ctx, opts)
		result.Files = append(result.Files, changes.Files...)
		result.Conflicts = append(result.Conflicts, changes.Conflicts...)
		result.Skills = append(result.Skills, changes.Skills...)
		if err != nil {
			return result, err
		}
		if row.binary != "" {
			opts.binary = row.binary
		}
		if row.name == "Driverforge SDK" || row.name == definitions.Title(definitions.Control4) || row.name == "Template" {
			opts.branch, opts.inBatch = "", true
		}
		if len(changes.Conflicts) > 0 {
			break
		}
	}
	sort.Strings(result.Files)
	result.Files = slices.Compact(result.Files)
	return result, nil
}

func writeUpgradeResult(w io.Writer, result upgradeApplied) error {
	return json.NewEncoder(w).Encode(result)
}

func upgradeBranch(ctx context.Context, dir, branch string) error {
	if branch == "" {
		return nil
	}
	if err := gitrepo.CreateBranch(ctx, dir, branch); err != nil {
		return clierr.WithCode(clierr.Wrap(err, "couldn't create the upgrade branch", "choose an unused branch name"), codeUsage)
	}
	return nil
}
