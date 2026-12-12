package proxyrules

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/driverforge/cli/internal/driverforgeapi"
	"github.com/driverforge/cli/internal/userconfig"
)

// Fetcher asks Anvil for the rules. *driverforgeapi.Client satisfies it.
type Fetcher interface {
	ProxyValidationRules(ctx context.Context, platform string, proxies, supportedOS []string) (driverforgeapi.ProxyValidationRules, error)
}

// Result is the rules for one run.
type Result struct {
	Rules   []Rules
	Unknown []string
	Cached  bool
}

// ErrUnsupportedFormat means Anvil sent rules this CLI can't read.
type ErrUnsupportedFormat struct{ Format int }

func (e ErrUnsupportedFormat) Error() string {
	return fmt.Sprintf("proxyrules: rule format %d is newer than this CLI reads (%d)", e.Format, Format)
}

type cacheEntry struct {
	FetchedAt time.Time                           `json:"fetched_at"`
	Response  driverforgeapi.ProxyValidationRules `json:"response"`
}

// cacheDir is where fetched rules are kept briefly. Variable for tests.
var cacheDir = func() string {
	dir, err := userconfig.CacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "proxy-rules")
}

var now = time.Now

func cacheKey(platform string, proxies, supportedOS []string) string {
	p, o := slices.Clone(proxies), slices.Clone(supportedOS)
	slices.Sort(p)
	slices.Sort(o)
	sum := sha256.Sum256([]byte(platform + "\x00" + strings.Join(p, ",") + "\x00" + strings.Join(o, ",")))
	return hex.EncodeToString(sum[:16]) + ".json"
}

// Load returns the rules for the proxies and OS releases, from a cached
// response while it is fresh and otherwise from Anvil.
func Load(ctx context.Context, fetcher Fetcher, platform string, proxies, supportedOS []string) (Result, error) {
	dir := cacheDir()
	path := ""
	if dir != "" {
		path = filepath.Join(dir, cacheKey(platform, proxies, supportedOS))
		if entry, ok := readCache(path); ok {
			result, err := decode(entry.Response)
			result.Cached = true
			return result, err
		}
	}
	response, err := fetcher.ProxyValidationRules(ctx, platform, proxies, supportedOS)
	if err != nil {
		return Result{}, err
	}
	result, err := decode(response)
	if err != nil {
		return Result{}, err
	}
	if path != "" {
		writeCache(path, cacheEntry{FetchedAt: now().UTC(), Response: response})
	}
	return result, nil
}

func readCache(path string) (cacheEntry, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return cacheEntry{}, false
	}
	var entry cacheEntry
	if json.Unmarshal(data, &entry) != nil {
		return cacheEntry{}, false
	}
	age := now().Sub(entry.FetchedAt)
	maxAge := time.Duration(entry.Response.MaxAgeSeconds) * time.Second
	return entry, age >= 0 && age < maxAge
}

// writeCache is best effort: a run that can't cache still has its rules.
func writeCache(path string, entry cacheEntry) {
	if entry.Response.MaxAgeSeconds <= 0 {
		return
	}
	data, err := json.Marshal(entry)
	if err != nil || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

func decode(response driverforgeapi.ProxyValidationRules) (Result, error) {
	if response.Format != Format {
		return Result{}, ErrUnsupportedFormat{Format: response.Format}
	}
	result := Result{Unknown: response.UnknownProxies, Rules: make([]Rules, 0, len(response.Rules))}
	for _, raw := range response.Rules {
		var rules Rules
		if err := json.Unmarshal(raw, &rules); err != nil {
			return Result{}, fmt.Errorf("proxyrules: decoding rules: %w", err)
		}
		result.Rules = append(result.Rules, rules)
	}
	return result, nil
}
