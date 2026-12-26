package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeMockProject(t *testing.T, override, settings string) (projDir, srcDir string) {
	t.Helper()
	projDir = t.TempDir()
	srcDir = filepath.Join(projDir, "src")
	for path, body := range map[string]string{
		filepath.Join(srcDir, "config.mock.lua"):            override,
		filepath.Join(projDir, ".driverforge", "test.json"): settings,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return projDir, srcDir
}

func TestConfigValuesPointTheDriverAtEachMock(t *testing.T) {
	var targets []string
	orig := localAddress
	localAddress = func(target string) (string, error) {
		targets = append(targets, target)
		return "192.168.1.50", nil
	}
	t.Cleanup(func() { localAddress = orig })

	projDir, srcDir := writeMockProject(t,
		`return { tv = "http://${mock.tv.host}:8080", cloud = "${mock.cloud.host}", here = "${mock.here.host}" }`,
		`{"mocks": {"tv": {"port": 8080}, "cloud": {"url": "http://10.0.0.9:9000"}, "here": {"url": "http://127.0.0.1:9000"}}}`)
	values, err := configValues(projDir, srcDir, "mock")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"mock.tv.host": "192.168.1.50", "mock.cloud.host": "10.0.0.9", "mock.here.host": "192.168.1.50"}
	if !reflect.DeepEqual(values, want) {
		t.Errorf("values = %v, want %v", values, want)
	}
	if len(targets) != 2 {
		t.Errorf("looked up this machine's address %d times, want once per mock running here", len(targets))
	}

	if values, err := configValues(projDir, srcDir, ""); err != nil || values != nil {
		t.Errorf("default build: %v, %v", values, err)
	}
}

func TestConfigValuesNeedEachMockConfigured(t *testing.T) {
	projDir, srcDir := writeMockProject(t, `return { api = "http://${mock.tv.host}:8080" }`, `{"mocks": {}}`)
	if _, err := configValues(projDir, srcDir, "mock"); errCode(err) != codeInvalidConfig {
		t.Errorf("err = %v (%s), want %s", err, errCode(err), codeInvalidConfig)
	}
}

func TestScenarioMockHostVariable(t *testing.T) {
	looked := 0
	orig := localAddress
	localAddress = func(string) (string, error) { looked++; return "192.168.1.50", nil }
	t.Cleanup(func() { localAddress = orig })

	projDir, srcDir := writeMockProject(t, "return {}", `{"mocks": {"tv": {"port": 8080}}}`)
	manifest := `<Driver type="c4z" name="acme-tv" squishLua="true"><Items><Item type="file" name="driver.xml"/></Items></Driver>`
	if err := os.WriteFile(filepath.Join(srcDir, "manifest.c4zproj"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	old := flagProjectDir
	flagProjectDir = projDir
	t.Cleanup(func() { flagProjectDir = old })
	wire := writeScenario(t, projDir, "wire.yaml", "name: Wire\nsteps: [{set: {property: IP Address, value: '${mock.tv.host}'}}]")
	other := writeScenario(t, projDir, "other.yaml", "name: Other\nsteps: [{set: {property: IP Address, value: '${mock.cloud.host}'}}]")

	in, err := loadScenarioInputs([]string{wire}, scenarioRunOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if in.vars["mock.tv.host"] != "192.168.1.50" || in.filename != "acme-tv.c4z" {
		t.Errorf("vars %v, driver %s", in.vars, in.filename)
	}

	looked = 0
	in, err = loadScenarioInputs([]string{wire}, scenarioRunOpts{vars: []string{"mock.tv.host=10.0.0.4"}})
	if err != nil || in.vars["mock.tv.host"] != "10.0.0.4" || looked != 0 {
		t.Errorf("--var didn't win: %v, %v, looked up %d times", in.vars, err, looked)
	}

	if _, err := loadScenarioInputs([]string{other}, scenarioRunOpts{}); errCode(err) != codeScenarioInvalid {
		t.Errorf("unknown mock: %v (%s)", err, errCode(err))
	}
	in, err = loadScenarioInputs([]string{other}, scenarioRunOpts{mocks: []string{"cloud=http://10.0.0.9:9000"}})
	if err != nil || in.vars["mock.cloud.host"] != "10.0.0.9" {
		t.Errorf("--mock host: %v, %v", in.vars, err)
	}
}
