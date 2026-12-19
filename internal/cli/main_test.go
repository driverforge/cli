package cli

import (
	"context"
	"github.com/driverforge/cli/internal/auth"
	"os"
	"testing"

	"github.com/driverforge/cli/internal/driverforgeapi"
	"github.com/driverforge/cli/internal/proxyrules"
)

// TestMain runs every test as a person at a terminal would, whatever shell the
// suite runs in: a coding agent's environment would otherwise switch commands
// to structured output. Tests of structured output opt in with t.Setenv.
func TestMain(m *testing.M) {
	_ = os.Setenv("DRIVERFORGE_AGENT_MODE", "false")
	_ = os.Unsetenv("DRIVERFORGE_OUTPUT")
	// Nothing a test runs reads or writes the person's own config, such as
	// the build's show-once hints.
	home, err := os.MkdirTemp("", "driverforge-cli-test")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("HOME", home)
	_ = os.Setenv("XDG_CONFIG_HOME", home+"/.config")
	_ = os.Setenv("XDG_CACHE_HOME", home+"/.cache")
	_ = os.Setenv("DRIVERFORGE_CREDENTIALS_BACKEND", "file")
	// The build fetches proxy rules from Driverforge; tests that want them
	// stub the graph and restore the real fetcher.
	proxyRulesFetcher = func() proxyrules.Fetcher { return offlineProxyRules{} }
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

type offlineProxyRules struct{}

func (offlineProxyRules) ProxyValidationRules(context.Context, string, []string) (driverforgeapi.ProxyValidationRules, error) {
	return driverforgeapi.ProxyValidationRules{}, auth.ErrNotLoggedIn
}
