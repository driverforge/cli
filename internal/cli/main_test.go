package cli

import (
	"context"
	"net"
	"os"
	"testing"

	"github.com/driverforge/cli/internal/definitions"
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
	// The build downloads the definitions; tests that want them stub the
	// loader. Offline, the OS check uses the CLI's own table.
	offline := &net.DNSError{Err: "offline", Name: "releases.driverforge.com", IsNotFound: true}
	loadDefinitions = func(context.Context, string, string) (definitions.Loaded, error) {
		return definitions.Loaded{}, offline
	}
	resolveDefinitions = func(context.Context, string, string) (definitions.Release, error) {
		return definitions.Release{}, offline
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
