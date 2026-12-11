package cli

import (
	"context"
	"errors"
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
	// validate fetches proxy rules from Driverforge; tests that want them
	// stub the graph and restore the real fetcher.
	proxyRulesFetcher = func() proxyrules.Fetcher { return offlineProxyRules{} }
	os.Exit(m.Run())
}

type offlineProxyRules struct{}

func (offlineProxyRules) ProxyValidationRules(context.Context, string, []string, []string) (driverforgeapi.ProxyValidationRules, error) {
	return driverforgeapi.ProxyValidationRules{}, errors.New("offline in tests")
}
