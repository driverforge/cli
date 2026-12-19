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
	ProxyValidationRules(ctx context.Context, platform string, proxies []string) (driverforgeapi.ProxyValidationRules, error)
}

// Result is the rules for one run.
type Result struct {
	Rules   []Rules
	Unknown []string
	Cached  bool
	// Stale means the refresh failed and the rules are an expired cached
	// copy: older rules check more than none.
	Stale bool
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

func cacheKey(platform string, proxies []string) string {
	p := slices.Clone(proxies)
	slices.Sort(p)
	sum := sha256.Sum256([]byte(platform + "\x00" + strings.Join(p, ",")))
	return hex.EncodeToString(sum[:16]) + ".json"
}

// Load returns the rules for the proxies, from a cached response while it is
// fresh and otherwise from Anvil. When Anvil can't be reached, an expired
// cached response is used rather than none.
func Load(ctx context.Context, fetcher Fetcher, platform string, proxies []string) (Result, error) {
	dir := cacheDir()
	path := ""
	if dir != "" {
		path = filepath.Join(dir, cacheKey(platform, proxies))
		if entry, fresh, ok := readCache(path); ok && fresh {
			result, err := decode(entry.Response)
			result.Cached = true
			return result, err
		}
	}
	response, err := fetcher.ProxyValidationRules(ctx, platform, proxies)
	if err != nil {
		if entry, _, ok := readCache(path); path != "" && ok {
			if result, decodeErr := decode(entry.Response); decodeErr == nil {
				result.Cached, result.Stale = true, true
				return result, nil
			}
		}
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

// readCache returns the cached entry at path, if any, and whether it is
// still fresh.
func readCache(path string) (entry cacheEntry, fresh, ok bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return cacheEntry{}, false, false
	}
	if json.Unmarshal(data, &entry) != nil {
		return cacheEntry{}, false, false
	}
	age := now().Sub(entry.FetchedAt)
	maxAge := time.Duration(entry.Response.MaxAgeSeconds) * time.Second
	return entry, age >= 0 && age < maxAge, true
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
