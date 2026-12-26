package scenario

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

// SettingsFile is the repo's test settings, relative to the project root.
const SettingsFile = ".driverforge/test.json"

// Settings is what scenarios run against (docs/scenarios.md#test-settings).
// Driver and DriverID are optional: without them the CLI works out the
// driver from the project and its instance from the controller.
type Settings struct {
	Driver   string                  `json:"driver,omitempty"`
	DriverID int                     `json:"driverId,omitempty"`
	Mocks    map[string]MockSettings `json:"mocks,omitempty"`
}

// MockSettings locates one device mock. Port is a mock running on this
// machine, the usual case and the same for everyone; URL is one running
// anywhere else.
type MockSettings struct {
	Port int    `json:"port,omitempty"`
	URL  string `json:"url,omitempty"`
}

// ControlURL is where the mock's control endpoints are, from this machine.
func (m MockSettings) ControlURL() string {
	if m.URL != "" {
		return m.URL
	}
	return "http://localhost:" + strconv.Itoa(m.Port)
}

func (s Settings) validate() error {
	for name, m := range s.Mocks {
		switch {
		case (m.Port == 0) == (m.URL == ""):
			return fmt.Errorf("mock %s needs one of port or url", name)
		case m.Port < 0 || m.Port > 65535:
			return fmt.Errorf("mock %s: port %d is out of range", name, m.Port)
		}
	}
	return nil
}

// LoadSettings reads the project's test settings. A missing file is empty
// settings.
func LoadSettings(projectDir string) (Settings, error) {
	var s Settings
	path := filepath.Join(projectDir, SettingsFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("test settings: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return s, fmt.Errorf("%s: %w", SettingsFile, err)
	}
	if err := s.validate(); err != nil {
		return s, fmt.Errorf("%s: %w", SettingsFile, err)
	}
	return s, nil
}
