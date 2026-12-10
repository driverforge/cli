package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/initdriver"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/internal/sdkrelease"
	"github.com/driverforge/cli/internal/ui"
	"github.com/driverforge/cli/internal/versioning"
)

// handleAlreadyInit handles a project that already carries .driverforge/config.json:
// it reports the setup and stops. Init sets a project up exactly once — it never
// mutates an existing one; SDK updates go through the `driverforge upgrade` picker.
func handleAlreadyInit(out io.Writer, proj project.Project, cfg *driverforgeconfig.Config, versioningFlag string) error {
	// Configs written before the versioning field existed: run the interview
	// once and record the choice, so --increment and deploys can bump.
	if !versioning.Valid(cfg.Versioning) {
		scheme, err := gatherVersioningScheme(out, proj, versioningFlag)
		if err != nil {
			return err
		}
		cfg.Versioning = scheme
		data, err := driverforgeconfig.Marshal(*cfg)
		if err != nil {
			return err
		}
		if err := os.WriteFile(driverforgeconfig.Path(proj.Dir), data, 0o644); err != nil {
			return err
		}
	}
	rows := [][2]string{
		{"project", cfg.Project.Name},
		{"SDK", cfg.SDKVersion},
	}
	if len(cfg.BuildTargets) > 0 {
		rows = append(rows, [2]string{"targets", strings.Join(cfg.BuildTargets, ", ")})
	}
	// A project can be recorded as set up and still be missing the pieces init
	// wrote — a deleted vendor bundle, an entry that lost its wiring. Point at the
	// repair when that's the case, rather than at upgrade, which only swaps the
	// bundle and would leave the real damage in place.
	tip := "Run `driverforge upgrade` to update the embedded SDK."
	if diag := initdriver.Diagnose(proj, len(cfg.BuildTargets) > 0, cfg.SDKDir); !diag.Healthy() {
		rows = append(rows, [2]string{"status", fmt.Sprintf("incomplete — %d check(s) failing", len(diag.Failed()))})
		tip = "Run `driverforge doctor` to restore what's missing."
	}
	if ui.Interactive(flagNoTUI) {
		ui.Fprintln(out, "\n"+ui.WarningBlock("This project is already set up for Driverforge.", rows, tip))
		return nil
	}
	fmt.Fprintln(out, "\nThis project is already set up for Driverforge.")
	fmt.Fprintf(out, "\n  Project:  %s\n  SDK:      %s\n", cfg.Project.Name, cfg.SDKVersion)
	if len(cfg.BuildTargets) > 0 {
		fmt.Fprintf(out, "  Targets:  %s\n", strings.Join(cfg.BuildTargets, ", "))
	}
	fmt.Fprintln(out, "\n"+tip)
	return nil
}

// runSDKUpdate re-embeds the Driverforge SDK at the version resolved from constraint
// (empty/"latest" → the newest published; an exact x.y.z → that build) and bumps
// .driverforge/config.json. It is the engine behind the `driverforge upgrade`
// picker's SDK row — selecting the row there is the consent to the change
// itself; the only prompts are init's branch wizard (an optional branch and
// commit to hold the change), asked once it is known something will change.
// The picker already withholds the row on a dirty git tree; the check here is
// the backstop for files that changed after the picker opened.
func runSDKUpdate(ctx context.Context, out io.Writer, proj project.Project, cfg *driverforgeconfig.Config, constraint string) error {
	if err := requireCleanTree(ctx, proj.Dir, "The SDK upgrade"); err != nil {
		return err
	}

	target, err := resolveSDKTarget(ctx, out, constraint)
	if err != nil {
		return err
	}
	// No early return on target == cfg.SDKVersion: even when the config records
	// the current version, the vendor bundle may be missing or hand-mangled, and
	// re-embedding it is a repair. fetchSDK is a cache hit for an already-held
	// version, and the len(changes) == 0 check below is the real "nothing to do".

	bundle, err := fetchSDK(ctx, out, target)
	if err != nil {
		return err
	}

	changes, err := sdkFileChanges(proj, cfg, target, bundle)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		fmt.Fprintf(out, "\n%s\n", ui.Success(fmt.Sprintf("Already on Driverforge SDK %s — nothing to update.", target)))
		return nil
	}

	// Same offer init makes: a branch (and commit) so the upgrade is one
	// reviewable, revertable unit rather than loose edits on the current branch.
	defBranch, defMsg := sdkUpdateBranchDefaults(target)
	branch, commitMsg, err := branchIntent(ctx, out, proj.Dir, defBranch, defMsg)
	if err != nil {
		return err
	}
	if err := executeFileChanges(ctx, out, proj, branch, commitMsg, changes); err != nil {
		return err
	}
	fmt.Fprintf(out, "\n%s\n", ui.Celebrate(fmt.Sprintf("Updated to Driverforge SDK %s!", target)))
	return nil
}

func sdkFileChanges(proj project.Project, cfg *driverforgeconfig.Config, target string, bundle []byte) ([]initdriver.Change, error) {
	newCfg := *cfg
	newCfg.SDKVersion = target
	cfgBytes, err := driverforgeconfig.Marshal(newCfg)
	if err != nil {
		return nil, err
	}

	var changes []initdriver.Change
	vendorCh, ok, err := fileChange(proj.Dir, initdriver.VendorBundlePath(proj.SrcDir, cfg.SDKDir), bundle)
	if err != nil {
		return nil, err
	}
	if ok {
		changes = append(changes, vendorCh)
	}
	cfgCh, ok, err := fileChange(proj.Dir, driverforgeconfig.Path(proj.Dir), cfgBytes)
	if err != nil {
		return nil, err
	}
	if ok {
		changes = append(changes, cfgCh)
	}
	return changes, nil
}

func applySDKUpdate(ctx context.Context, out io.Writer, proj project.Project, cfg *driverforgeconfig.Config, target, branch string) ([]string, error) {
	if err := requireCleanTree(ctx, proj.Dir, "The SDK upgrade"); err != nil {
		return nil, err
	}
	bundle, err := fetchSDK(ctx, out, target)
	if err != nil {
		return nil, err
	}
	changes, err := sdkFileChanges(proj, cfg, target, bundle)
	if err != nil || len(changes) == 0 {
		return nil, err
	}
	if err := requireCleanTree(ctx, proj.Dir, "The SDK upgrade"); err != nil {
		return nil, err
	}
	if err := executeFileChanges(ctx, out, proj, branch, "", changes); err != nil {
		return nil, err
	}
	files := make([]string, 0, len(changes))
	for _, change := range changes {
		files = append(files, change.RelPath)
	}
	return files, nil
}

// branchIntent is the branch wizard runSDKUpdate consults. It is a variable so
// tests can stand in for the interactive prompts, which need a terminal.
var branchIntent = gatherBranchIntent

// sdkUpdateBranchDefaults are the branch name and commit message the SDK
// upgrade's branch wizard suggests for an update to version.
func sdkUpdateBranchDefaults(version string) (branch, commitMsg string) {
	return "driverforge-sdk-" + version, "chore: update Driverforge SDK to " + version
}

// resolveSDKTarget turns a constraint into the concrete version to install. Empty
// or "latest" resolves the newest published build (a network lookup behind a
// spinner); an exact x.y.z is taken as-is; a partial/invalid constraint is a
// friendly error (sdkrelease.ResolveConstraint).
func resolveSDKTarget(ctx context.Context, out io.Writer, constraint string) (string, error) {
	c := strings.TrimSpace(constraint)
	if c != "" && c != "latest" {
		if _, err := sdkrelease.ResolveConstraint(c); err != nil {
			return "", err
		}
		return c, nil
	}
	var version string
	err := ui.WaitFor(ctx, out, ui.Interactive(flagNoTUI), "Checking for the latest Driverforge SDK…", func() (string, error) {
		rel, e := sdkrelease.Resolve(ctx, "latest")
		if e != nil {
			return "", e
		}
		version = rel.Version
		return "Latest Driverforge SDK: " + rel.Version, nil
	})
	if err != nil {
		return "", err
	}
	return version, nil
}

// fetchSDK returns the bundle for an exact version, cache-first. Unlike init's
// resolveSDK it never asks permission to download — the caller already chose to
// update — it just shows a spinner while fetching an uncached build.
func fetchSDK(ctx context.Context, out io.Writer, version string) ([]byte, error) {
	if sdkrelease.IsCached(version) {
		p, err := sdkrelease.CachedPath(version)
		if err != nil {
			return nil, err
		}
		bundle, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(out, "\n%s\n", ui.Success("Using installed Driverforge SDK "+version))
		return bundle, nil
	}
	p, _, err := downloadSDK(ctx, out, version, fmt.Sprintf("Downloading Driverforge SDK %s…", version))
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

// loadSDK resolves the SDK bundle to embed and reads it, printing the version.
// It is latest-first: one manifest round-trip resolves the current release, a
// cached copy of that version is used without downloading, and only a NEW
// version asks to download. When the release store is unreachable it falls
// back to the newest cached bundle (with a visible warning), so init still
// works offline. Updating later is the `driverforge upgrade` picker.
func loadSDK(ctx context.Context, out io.Writer) (bundle []byte, version string, err error) {
	bundlePath, version, cached, err := resolveSDK(ctx, out)
	if err != nil {
		return nil, "", err
	}
	bundle, err = os.ReadFile(bundlePath)
	if err != nil {
		return nil, "", err
	}
	// A fresh download already announced itself via the spinner's ✓ line; only
	// the cached case needs a line here.
	if cached {
		fmt.Fprintf(out, "\n%s\n", ui.Success(fmt.Sprintf("Using installed Driverforge SDK %s (latest)", version)))
	}
	return bundle, version, nil
}

// sdkResolveTimeout bounds the latest-release manifest check so an offline
// init falls back to the cache quickly instead of hanging on the store.
const sdkResolveTimeout = 5 * time.Second

// resolveSDK resolves the bundle to embed, latest-first: the store's current
// release (cache-satisfied when already downloaded), falling back to the
// newest cached bundle when the store can't be reached. Embedding the newest
// CACHED version unconditionally — the previous policy — silently produced
// stale inits once the cache lagged the store.
func resolveSDK(ctx context.Context, out io.Writer) (path, version string, cached bool, err error) {
	rctx, cancel := context.WithTimeout(ctx, sdkResolveTimeout)
	defer cancel()
	rel, rerr := sdkrelease.Resolve(rctx, "latest")
	if rerr != nil {
		// Store unreachable — offline init still works from the cache, but say
		// so: the cached bundle may lag the actual latest.
		if v, p, ok, cerr := sdkrelease.NewestCached(); cerr == nil && ok {
			fmt.Fprintf(out, "\n%s\n", ui.Warning(fmt.Sprintf("couldn't reach the release store — using installed Driverforge SDK %s (run `driverforge upgrade` later to check for updates)", v)))
			return p, v, false, nil // false: the warning already announced it
		}
		return "", "", false, clierr.WrapT(rerr, "Driverforge SDK unavailable",
			"couldn't reach the release store and no Driverforge SDK is installed locally",
			"check your connection and re-run `driverforge init`")
	}

	if sdkrelease.IsCached(rel.Version) {
		p, err := sdkrelease.CachedPath(rel.Version)
		if err != nil {
			return "", "", false, err
		}
		return p, rel.Version, true, nil
	}
	// Without a terminal, running init is the consent: the download only
	// fills the local cache.
	if ui.Interactive(flagNoTUI) {
		ok, err := ui.Confirm(
			fmt.Sprintf("Driverforge SDK %s isn't installed locally. Download it now?", rel.Version),
			"Fetched from releases.driverforge.com into your local cache.", true)
		if err != nil {
			return "", "", false, err
		}
		if !ok {
			return "", "", false, sdkDownloadDeclined()
		}
	}
	p, v, err := downloadSDK(ctx, out, rel.Version, fmt.Sprintf("Downloading Driverforge SDK %s…", rel.Version))
	return p, v, false, err
}

// downloadSDK fetches the SDK for constraint behind a spinner, replacing it with
// a ✓ line naming the resolved version.
func downloadSDK(ctx context.Context, out io.Writer, constraint, label string) (path, version string, err error) {
	werr := ui.WaitFor(ctx, out, ui.Interactive(flagNoTUI), label, func() (string, error) {
		p, v, e := sdkrelease.EnsureCached(ctx, constraint)
		if e != nil {
			return "", e
		}
		path, version = p, v
		return fmt.Sprintf("Downloaded Driverforge SDK %s", v), nil
	})
	if werr != nil {
		return "", "", werr
	}
	return path, version, nil
}

// sdkDownloadDeclined is the friendly stop when the user declines the download —
// init can't proceed without an SDK to embed.
func sdkDownloadDeclined() error {
	return &clierr.UserError{
		Title:   "Driverforge SDK required",
		Message: "driverforge init needs the Driverforge SDK to continue",
		Hint:    "re-run and allow the download",
	}
}
