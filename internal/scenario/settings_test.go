package scenario

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSettings(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".driverforge"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, SettingsFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSettingsLocateAMockByPortOrURL(t *testing.T) {
	s, err := LoadSettings(writeSettings(t, `{"mocks": {"tv": {"port": 8080}, "cloud": {"url": "http://10.0.0.9:9000"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Mocks["tv"].ControlURL(); got != "http://localhost:8080" {
		t.Errorf("tv = %s", got)
	}
	if got := s.Mocks["cloud"].ControlURL(); got != "http://10.0.0.9:9000" {
		t.Errorf("cloud = %s", got)
	}
}

func TestSettingsRejectAMockWithoutOneLocation(t *testing.T) {
	for body, want := range map[string]string{
		`{"mocks": {"tv": {}}}`:                                  "one of port or url",
		`{"mocks": {"tv": {"port": 8080, "url": "http://x:1"}}}`: "one of port or url",
		`{"mocks": {"tv": {"port": 70000}}}`:                     "out of range",
	} {
		if _, err := LoadSettings(writeSettings(t, body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", body, err, want)
		}
	}
}
