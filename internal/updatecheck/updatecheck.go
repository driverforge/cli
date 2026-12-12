// Package updatecheck implements a polite "a newer version is available" notice
// (an update *notifier*, not a self-updater).
//
// It reads the same release manifest the Driverforge SDK and agent publish to
// Azure Blob Storage (https://releases.driverforge.com/driverforge-releases/<artifact>/
// latest/manifest.json — a JSON doc whose `version` field is the latest release),
// compares it to the embedded build version, and prints a one-line, channel-aware
// upgrade hint to stderr.
//
// It is designed to be unobtrusive. Every command starts a background fetch of
// the manifest (StartBackground) that refreshes a local cache; the banner (Notify)
// reads only that cache, so it never waits on the network. The fetch is also how
// the release store learns which CLI versions are in use: the request carries the
// versioned User-Agent and nothing else. The banner never prints on stdout or in
// CI/non-TTY/scripts, and both the fetch and the banner are off under
// NO_UPDATE_NOTIFIER. DO_NOT_TRACK governs telemetry, not this check.
package updatecheck

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/muesli/termenv"
	"golang.org/x/term"

	"github.com/driverforge/cli/internal/background"
	"github.com/driverforge/cli/internal/httpclient"
	"github.com/driverforge/cli/internal/userconfig"
)

const (
	defaultManifestURL = "https://releases.driverforge.com/driverforge-releases/driverforge-cli/latest/manifest.json"
	// backgroundTimeout bounds the per-command background fetch.
	backgroundTimeout = 2 * time.Second
)

var httpClient = httpclient.New(3 * time.Second)

// StartBackground refreshes the cached latest version without blocking the
// command: the fetch runs in the background (tracked, so exit grants it a short
// grace period) under a ~2s timeout. It runs in CI and non-TTY too — only the
// banner is suppressed there. It is skipped for dev builds, when the caller
// opted out (--no-update-check) and under NO_UPDATE_NOTIFIER. A
// failed fetch leaves the cache, and its last known version, untouched.
func StartBackground(ctx context.Context, current string, disabled bool) {
	if disabled || os.Getenv("NO_UPDATE_NOTIFIER") != "" {
		return
	}
	if _, ok := parseVersion(current); !ok {
		return // dev / non-release build — nothing meaningful to compare
	}
	url := manifestURL()
	background.Go(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), backgroundTimeout)
		defer cancel()
		if latest, err := latestFromManifest(ctx, url); err == nil {
			writeCache(cacheData{LatestVersion: latest, CheckedAt: time.Now()})
		}
	})
}

// Notify prints an upgrade hint to w if the cached latest release is newer than
// current. It reads only the cache a previous run's background fetch wrote and
// never touches the network. It is a no-op when checks are disabled, when
// running headless (CI / non-TTY), or when the current build is not a released
// version (e.g. a local "dev" build).
func Notify(current string, w io.Writer) {
	if os.Getenv("NO_UPDATE_NOTIFIER") != "" || os.Getenv("CI") != "" {
		return
	}
	if _, ok := parseVersion(current); !ok {
		return // dev / non-release build — nothing meaningful to compare
	}
	if f, ok := w.(*os.File); ok && !term.IsTerminal(int(f.Fd())) {
		return // piped/redirected — don't pollute non-interactive output
	}

	c, ok := readCache()
	if !ok || c.LatestVersion == "" {
		return
	}
	latest := c.LatestVersion
	if cmp, ok := compareVersions(latest, current); !ok || cmp <= 0 {
		return
	}
	fmt.Fprintln(w, formatNotice(current, latest))
}

// LatestCLI returns the latest released driverforge CLI version, or "" when
// unknown. It always fetches the manifest live, bypassing the daily cache —
// `driverforge upgrade` is an explicit ask, and a day-old answer would hide a
// release the user already knows about. A successful fetch refreshes the cache
// so the passive notifier benefits; a failure leaves the cache alone and
// returns "" (the caller renders "couldn't check").
func LatestCLI(ctx context.Context) string {
	latest, err := latestFromManifest(ctx, manifestURL())
	if err != nil {
		return ""
	}
	writeCache(cacheData{LatestVersion: latest, CheckedAt: time.Now()})
	return latest
}

// ManifestURL is the CLI release manifest location. Exported so the self-updater
// resolves the same store this package checks against — an upgrade must install
// the release the notice announced, not one from a different origin.
func ManifestURL() string { return manifestURL() }

// manifestURL is the CLI release manifest location (env-overridable for tests).
func manifestURL() string {
	if u := os.Getenv("DRIVERFORGE_UPDATE_MANIFEST_URL"); u != "" {
		return u
	}
	return defaultManifestURL
}

// IsNewer reports whether candidate is a strictly newer release than current.
// False if either is not a parseable release version.
func IsNewer(candidate, current string) bool {
	cmp, ok := compareVersions(candidate, current)
	return ok && cmp > 0
}

// UpgradeHint returns the right CLI-upgrade command for how this binary was
// installed (brew/scoop/installer), for display by `driverforge upgrade`.
func UpgradeHint() string { return upgradeHint() }

type manifest struct {
	Version string `json:"version"`
}

type cacheData struct {
	LatestVersion string    `json:"latestVersion"`
	CheckedAt     time.Time `json:"checkedAt"`
}

func latestFromManifest(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("update manifest: HTTP %d", resp.StatusCode)
	}
	var m manifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); err != nil {
		return "", err
	}
	if m.Version == "" {
		return "", fmt.Errorf("update manifest: missing version")
	}
	return m.Version, nil
}

// formatNotice points at `driverforge upgrade`, which replaces the binary in
// place and, where it can't, prints the package manager's command itself.
func formatNotice(current, latest string) string {
	currentVersion := strings.TrimPrefix(strings.TrimSpace(current), "v")
	currentTag := "v" + currentVersion
	latestTag := "v" + strings.TrimPrefix(strings.TrimSpace(latest), "v")
	changes := "https://github.com/driverforge/cli/compare/" + url.PathEscape(currentTag) + "..." + url.PathEscape(latestTag) + "?diff=unified&w"
	label := "What's new since " + currentVersion
	link := label + ": " + changes
	if terminal := os.Getenv("TERM"); terminal != "" && terminal != "dumb" {
		link = termenv.Hyperlink(changes, label)
	}
	return fmt.Sprintf("\ndriverforge %s is available (you have %s). Upgrade: driverforge upgrade\n%s", latest, current, link)
}

// upgradeHint returns the right upgrade command for how this binary was
// installed, inferred from the executable's path.
//
// Published contract: the go.driverforge.com slugs below are printed by every
// released binary that outlives this one — an old CLI's only route to an upgrade
// is the URL it already has baked in. Repoint the slug in Shlink when a target
// moves; never retire it. /get in particular is piped straight into a shell, so
// it must always resolve to the install script and nothing else.
func upgradeHint() string {
	exe, err := os.Executable()
	if err == nil {
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
			exe = resolved
		}
	}
	return hintForPath(exe, runtime.GOOS)
}

// hintForPath is upgradeHint's decision, split out so the mapping from install
// location to command can be tested without being the binary under test.
func hintForPath(exe, goos string) string {
	// Normalise both separators rather than filepath.ToSlash, which only rewrites
	// backslashes on Windows builds — this decision should not depend on the host
	// that compiled it.
	p := strings.ToLower(strings.ReplaceAll(exe, `\`, "/"))
	switch {
	case strings.Contains(p, "/cellar/"), strings.Contains(p, "/caskroom/"),
		strings.Contains(p, "/homebrew/"), strings.Contains(p, "linuxbrew"):
		// The refresh is not optional: `brew upgrade` compares against the cask
		// definition in the local tap checkout, so without `brew update` first it
		// reports everything up to date and exits 0. Telling a user to run a
		// command that silently does nothing is worse than telling them nothing.
		return "brew update && brew upgrade driverforge"
	case strings.Contains(p, "/scoop/"):
		// Same staleness trap: bare `scoop update` is what refreshes the bucket
		// manifests that `scoop update <app>` then compares against.
		return "scoop update && scoop update driverforge"
	case goos == "windows":
		// The POSIX shell installer can't run on Windows; point at the docs.
		return "see https://go.driverforge.com/install"
	default:
		return `sh -c "$(curl -fsSL https://go.driverforge.com/get)"`
	}
}

// parseVersion parses a "MAJOR.MINOR.PATCH" version (any leading 'v' and any
// pre-release/build suffix are ignored). ok is false for non-release strings.
func parseVersion(v string) ([3]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// compareVersions returns 1 if a>b, -1 if a<b, 0 if equal. ok is false unless
// both values share a comparable scheme: semver "MAJOR.MINOR.PATCH" (the CLI
// and SDK), or a plain date-stamped integer (the agent's YYYYMMDDNN builds).
// Mixed schemes are not comparable.
func compareVersions(a, b string) (int, bool) {
	if av, aok := parseVersion(a); aok {
		bv, bok := parseVersion(b)
		if !bok {
			return 0, false
		}
		for i := 0; i < 3; i++ {
			if av[i] != bv[i] {
				if av[i] > bv[i] {
					return 1, true
				}
				return -1, true
			}
		}
		return 0, true
	}
	ai, aok := parseIntVersion(a)
	bi, bok := parseIntVersion(b)
	if !aok || !bok {
		return 0, false
	}
	switch {
	case ai > bi:
		return 1, true
	case ai < bi:
		return -1, true
	}
	return 0, true
}

// parseIntVersion parses a date-stamped integer version (the agent's scheme,
// e.g. "2026072201"). ok is false for anything else.
func parseIntVersion(v string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func cacheFile() string {
	dir, err := userconfig.CacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "update-check.json")
}

func readCache() (cacheData, bool) {
	path := cacheFile()
	if path == "" {
		return cacheData{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cacheData{}, false
	}
	var c cacheData
	if err := json.Unmarshal(data, &c); err != nil {
		return cacheData{}, false
	}
	return c, true
}

func writeCache(c cacheData) {
	path := cacheFile()
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	data, err := json.Marshal(c)
	if err != nil {
		return
	}
	// Write then rename: the banner may read the cache while the background
	// fetch is still writing it, and must never see a torn file.
	tmp, err := os.CreateTemp(filepath.Dir(path), "update-check-*.tmp")
	if err != nil {
		return
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), path) != nil {
		_ = os.Remove(tmp.Name())
	}
}
