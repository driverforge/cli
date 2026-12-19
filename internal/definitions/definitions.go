// Package definitions resolves, verifies and caches a platform's
// definitions: the proxy rules and DriverWorks API versions the driver
// checks and fuzzing run against. They're generated from the platform
// vendor's published docs and released apart from the CLI, the way the SDK
// is, so a project can pin them and a new release can't change an
// unchanged commit's checks.
//
// Each release is a signed manifest and a zip wrapping definitions.json, at
// https://releases.driverforge.com/driverforge-releases/<platform>-definitions/<version|latest>/.
// Versions are date-based (YYYYMMDDNN). A downloaded version is cached for
// good, because a published version never changes.
package definitions

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/driverforge/cli/internal/httpclient"
	"github.com/driverforge/cli/internal/proxyrules"
	"github.com/driverforge/cli/internal/releaseverify"
	"github.com/driverforge/cli/internal/userconfig"
	"github.com/driverforge/cli/pkg/c4api"
)

// Format is the definitions document format this CLI reads.
const Format = 1

// Control4 is the platform every project targets today.
const Control4 = "control4"

const (
	defaultBaseURL = "https://releases.driverforge.com/driverforge-releases"
	documentName   = "definitions.json"
	// latestMaxAge is how long a project without a pin trusts the version
	// latest last resolved to, so builds don't ask on every run.
	latestMaxAge = time.Hour
	maxDocument  = 32 << 20
)

var (
	versionRe      = regexp.MustCompile(`^20\d{6}\d{2}$`)
	downloadClient = httpclient.New(60 * time.Second)
	now            = time.Now
)

// Definitions is one platform's published definitions.
type Definitions struct {
	Format   int                `json:"format"`
	Platform string             `json:"platform"`
	Proxies  []proxyrules.Rules `json:"proxies"`
	API      c4api.VersionTable `json:"api"`
}

// Rules returns the rules for each proxy, by the name driver.xml uses or an
// alias, and the proxies the definitions have no rules for.
func (d *Definitions) Rules(proxies []string) (found []proxyrules.Rules, unknown []string) {
	for _, proxy := range proxies {
		i := slices.IndexFunc(d.Proxies, func(r proxyrules.Rules) bool {
			return r.Proxy == proxy || slices.Contains(r.Aliases, proxy)
		})
		if i < 0 {
			unknown = append(unknown, proxy)
			continue
		}
		rules := d.Proxies[i]
		rules.Proxy = proxy
		found = append(found, rules)
	}
	return found, unknown
}

// Loaded is the definitions for one run and where they came from.
type Loaded struct {
	*Definitions
	Version string
	// Stale means latest couldn't be resolved, so the newest cached version
	// stands in.
	Stale bool
}

// Release is a published version, from its verified manifest.
type Release struct {
	Version    string
	Platform   string
	Format     int
	ReleasedAt time.Time
	zipURL     string
	sha256     string
}

// ErrUnsupportedFormat means the definitions are newer than this CLI reads.
type ErrUnsupportedFormat struct{ Format int }

func (e ErrUnsupportedFormat) Error() string {
	return fmt.Sprintf("definitions: format %d is newer than this CLI reads (%d)", e.Format, Format)
}

// ErrInvalidVersion means a version isn't YYYYMMDDNN.
type ErrInvalidVersion struct{ Version string }

func (e ErrInvalidVersion) Error() string {
	return fmt.Sprintf("definitions: %q isn't a definitions version, like 2026121601", e.Version)
}

// ValidVersion reports whether v is a definitions version, YYYYMMDDNN.
func ValidVersion(v string) bool { return versionRe.MatchString(v) }

func baseURL() string {
	if u := os.Getenv("DRIVERFORGE_RELEASES_BASE_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return defaultBaseURL
}

func manifestURL(platform, version string) string {
	return fmt.Sprintf("%s/%s-definitions/%s/manifest.json", baseURL(), platform, version)
}

type manifestDoc struct {
	Version    string    `json:"version"`
	Platform   string    `json:"platform"`
	Format     int       `json:"format"`
	ReleasedAt time.Time `json:"releasedAt"`
	Artifacts  []struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	} `json:"artifacts"`
}

// Resolve fetches and verifies the manifest for a version, or for the latest
// when version is empty.
func Resolve(ctx context.Context, platform, version string) (Release, error) {
	name := version
	if name == "" {
		name = "latest"
	} else if !ValidVersion(version) {
		return Release{}, ErrInvalidVersion{Version: version}
	}
	url := manifestURL(platform, name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Release{}, err
	}
	resp, err := downloadClient.Do(req)
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden {
		return Release{}, ErrNotPublished{Platform: platform, Version: version}
	}
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("definitions: manifest %s: HTTP %d", url, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Release{}, fmt.Errorf("definitions: reading manifest: %w", err)
	}
	// Verify before parsing: nothing in an unverified manifest may steer what
	// happens next.
	signature, err := releaseverify.FetchSignature(ctx, downloadClient, url)
	if err != nil {
		return Release{}, err
	}
	if err := releaseverify.VerifyManifest(title(platform)+" definitions", raw, signature); err != nil {
		return Release{}, err
	}
	var m manifestDoc
	if err := json.Unmarshal(raw, &m); err != nil {
		return Release{}, fmt.Errorf("definitions: decoding manifest: %w", err)
	}
	if !ValidVersion(m.Version) || m.Platform != platform || len(m.Artifacts) == 0 || m.Artifacts[0].URL == "" {
		return Release{}, fmt.Errorf("definitions: manifest %s doesn't describe %s definitions", url, platform)
	}
	if version != "" && m.Version != version {
		return Release{}, fmt.Errorf("definitions: manifest %s is for version %s", url, m.Version)
	}
	return Release{Version: m.Version, Platform: m.Platform, Format: m.Format, ReleasedAt: m.ReleasedAt,
		zipURL: m.Artifacts[0].URL, sha256: m.Artifacts[0].SHA256}, nil
}

// ErrNotPublished means the release store has no such version.
type ErrNotPublished struct{ Platform, Version string }

func (e ErrNotPublished) Error() string {
	if e.Version == "" {
		return fmt.Sprintf("definitions: no %s definitions are published yet", e.Platform)
	}
	return fmt.Sprintf("definitions: %s definitions %s aren't published", e.Platform, e.Version)
}

// Load returns the definitions for a project: the pinned version, or the
// latest when pin is empty. A pinned version that's cached needs no network.
// When latest can't be resolved, the newest cached version stands in.
func Load(ctx context.Context, platform, pin string) (Loaded, error) {
	if pin != "" {
		if !ValidVersion(pin) {
			return Loaded{}, ErrInvalidVersion{Version: pin}
		}
		if d, err := readCached(platform, pin); err == nil {
			return Loaded{Definitions: d, Version: pin}, nil
		}
		rel, err := Resolve(ctx, platform, pin)
		if err != nil {
			return Loaded{}, err
		}
		d, err := fetch(ctx, rel)
		return Loaded{Definitions: d, Version: pin}, err
	}
	if version, ok := freshLatest(platform); ok {
		if d, err := readCached(platform, version); err == nil {
			return Loaded{Definitions: d, Version: version}, nil
		}
	}
	rel, err := Resolve(ctx, platform, "")
	if err != nil {
		var notPublished ErrNotPublished
		if !errors.As(err, &notPublished) {
			if version, ok := newestCached(platform); ok {
				if d, readErr := readCached(platform, version); readErr == nil {
					return Loaded{Definitions: d, Version: version, Stale: true}, nil
				}
			}
		}
		return Loaded{}, err
	}
	d, err := readCached(platform, rel.Version)
	if err != nil {
		if d, err = fetch(ctx, rel); err != nil {
			return Loaded{}, err
		}
	}
	rememberLatest(platform, rel.Version)
	return Loaded{Definitions: d, Version: rel.Version}, nil
}

// fetch downloads, verifies and caches a release.
func fetch(ctx context.Context, rel Release) (*Definitions, error) {
	if rel.Format > Format {
		return nil, ErrUnsupportedFormat{Format: rel.Format}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.zipURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := downloadClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("definitions: download %s: HTTP %d", rel.zipURL, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxDocument))
	if err != nil {
		return nil, fmt.Errorf("definitions: reading download: %w", err)
	}
	sum := sha256.Sum256(raw)
	if err := releaseverify.Verify(title(rel.Platform)+" definitions", hex.EncodeToString(sum[:]), rel.sha256); err != nil {
		return nil, err
	}
	document, err := extract(raw)
	if err != nil {
		return nil, err
	}
	d, err := decode(document, rel.Platform)
	if err != nil {
		return nil, err
	}
	if path := cachedPath(rel.Platform, rel.Version); path != "" {
		writeAtomic(path, document)
	}
	return d, nil
}

func extract(zipData []byte) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return nil, fmt.Errorf("definitions: not a valid zip: %w", err)
	}
	for _, f := range zr.File {
		if f.Name != documentName {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("definitions: %w", err)
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, maxDocument))
	}
	return nil, fmt.Errorf("definitions: zip doesn't contain %s", documentName)
}

func decode(document []byte, platform string) (*Definitions, error) {
	var d Definitions
	if err := json.Unmarshal(document, &d); err != nil {
		return nil, fmt.Errorf("definitions: decoding: %w", err)
	}
	if d.Format > Format {
		return nil, ErrUnsupportedFormat{Format: d.Format}
	}
	if d.Format < 1 || d.Platform != platform {
		return nil, fmt.Errorf("definitions: document isn't %s definitions", platform)
	}
	return &d, nil
}

// title is the platform's name as people write it.
func title(platform string) string {
	if platform == Control4 {
		return "Control4"
	}
	return platform
}

// Title is the platform's definitions as people name them, e.g. "Control4 definitions".
func Title(platform string) string { return title(platform) + " definitions" }

// cacheRoot is where downloaded versions live. Variable for tests.
var cacheRoot = func() string {
	dir, err := userconfig.CacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "definitions")
}

func cachedPath(platform, version string) string {
	root := cacheRoot()
	if root == "" || !ValidVersion(version) {
		return ""
	}
	return filepath.Join(root, platform, version, documentName)
}

func readCached(platform, version string) (*Definitions, error) {
	path := cachedPath(platform, version)
	if path == "" {
		return nil, os.ErrNotExist
	}
	document, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return decode(document, platform)
}

func newestCached(platform string) (string, bool) {
	root := cacheRoot()
	if root == "" {
		return "", false
	}
	entries, err := os.ReadDir(filepath.Join(root, platform))
	if err != nil {
		return "", false
	}
	newest := ""
	for _, e := range entries {
		// Same width, so they compare as strings.
		if ValidVersion(e.Name()) && e.Name() > newest {
			if _, err := os.Stat(cachedPath(platform, e.Name())); err == nil {
				newest = e.Name()
			}
		}
	}
	return newest, newest != ""
}

type latestPointer struct {
	Version   string    `json:"version"`
	CheckedAt time.Time `json:"checked_at"`
}

func latestPath(platform string) string {
	root := cacheRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, platform, "latest.json")
}

func freshLatest(platform string) (string, bool) {
	path := latestPath(platform)
	if path == "" {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var p latestPointer
	if json.Unmarshal(data, &p) != nil || !ValidVersion(p.Version) {
		return "", false
	}
	age := now().Sub(p.CheckedAt)
	return p.Version, age >= 0 && age < latestMaxAge
}

func rememberLatest(platform, version string) {
	if path := latestPath(platform); path != "" {
		data, _ := json.Marshal(latestPointer{Version: version, CheckedAt: now().UTC()})
		writeAtomic(path, data)
	}
}

// writeAtomic is best effort: a run that can't cache still has its definitions.
func writeAtomic(path string, data []byte) {
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".definitions-*.tmp")
	if err != nil {
		return
	}
	_, writeErr := tmp.Write(data)
	if closeErr := tmp.Close(); writeErr != nil || closeErr != nil || os.Rename(tmp.Name(), path) != nil {
		_ = os.Remove(tmp.Name())
	}
}
