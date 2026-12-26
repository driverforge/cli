package cli

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/orgctx"
	"github.com/driverforge/cli/internal/scenario"
	"github.com/driverforge/cli/pkg/c4z"
)

// configValues fills the placeholders a configuration's config override uses:
// ${mock.<name>.host}, the address the driver on the controller reaches a
// device mock at. It is nil when the override uses none.
func configValues(projDir, srcDir, configuration string) (map[string]string, error) {
	if configuration == "" {
		return nil, nil
	}
	src, err := os.ReadFile(filepath.Join(srcDir, "config."+configuration+".lua"))
	if err != nil {
		return nil, nil // the build reports a missing override
	}
	refs := c4z.ConfigReferences(src)
	if len(refs) == 0 {
		return nil, nil
	}
	settings, err := scenario.LoadSettings(projDir)
	if err != nil {
		return nil, clierr.WithCode(clierr.User("The test settings can't be read.", err.Error()), codeInvalidConfig)
	}
	values := make(map[string]string, len(refs))
	for _, ref := range refs {
		name := strings.TrimSuffix(strings.TrimPrefix(ref, "mock."), ".host")
		m, ok := settings.Mocks[name]
		if !ok {
			return nil, clierr.WithCode(clierr.User(
				fmt.Sprintf("config.%s.lua uses ${%s}, but there's no mock named %s.", configuration, ref, name),
				fmt.Sprintf(`Add it to mocks in %s, such as "%s": {"port": 8080}.`, scenario.SettingsFile, name)), codeInvalidConfig)
		}
		if values[ref], err = mockHost(m); err != nil {
			return nil, err
		}
	}
	return values, nil
}

// mockHost is the address the controller reaches a mock at: the host of a
// mock running elsewhere, or this machine's address towards the controller
// for one running here, since localhost on the controller is the controller.
func mockHost(m scenario.MockSettings) (string, error) {
	if u, err := url.Parse(m.URL); m.URL != "" && err == nil && !isLoopbackHost(u.Hostname()) {
		return u.Hostname(), nil
	}
	host, err := localAddress(controllerAddress())
	if err != nil {
		return "", clierr.WithCode(clierr.User("This machine's address on the controller's network can't be found.",
			"Connect to the development controller's network, or give the mock a url in "+scenario.SettingsFile+"."), codeNotAvailable)
	}
	return host, nil
}

func isLoopbackHost(host string) bool {
	if host == "" || strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// controllerAddress is the selected controller's address, or a public test
// address when none is selected, which picks the default route.
func controllerAddress() string {
	if dev, err := orgctx.CurrentDevice(); err == nil {
		if dev.IP != "" {
			return dev.IP
		}
		if dev.Hostname != "" {
			return dev.Hostname
		}
	}
	return "192.0.2.1"
}

// localAddress is this machine's address on the route to target. Dialing UDP
// sends nothing; it only chooses the route. A variable so tests can fix it.
var localAddress = func(target string) (string, error) {
	conn, err := net.Dial("udp", net.JoinHostPort(target, "9"))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr.IP.IsLoopback() || addr.IP.IsUnspecified() {
		return "", fmt.Errorf("no network address towards %s", target)
	}
	return addr.IP.String(), nil
}
