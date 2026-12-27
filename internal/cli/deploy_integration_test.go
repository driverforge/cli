package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/driverforge/cli/internal/auth"
	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/orgctx"
)

const xmlV1 = `<devicedata>
  <name>Test</name>
  <version>000001</version>
  <config>
    <script jit="1" file="driver.lua"/>
    <actions>
      <action><name>Alpha</name><command>A</command></action>
    </actions>
  </config>
</devicedata>`

// xmlV2 renames the action → structural change.
const xmlV2 = `<devicedata>
  <name>Test</name>
  <version>000002</version>
  <config>
    <script jit="1" file="driver.lua"/>
    <actions>
      <action><name>Renamed</name><command>A</command></action>
    </actions>
  </config>
</devicedata>`

func writeC4z(t *testing.T, path, driverXML, driverLua string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, content := range map[string]string{"driver.xml": driverXML, "driver.lua": driverLua} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

// fakeAgent serves the deploy-server protocol over TLS. All shared state is
// mutex-guarded so the test is clean under -race (handlers run on server
// goroutines).
type fakeAgent struct {
	mu        sync.Mutex
	instances map[string][]int // filename -> device IDs of its instances
}

func newFakeAgent() *fakeAgent { return &fakeAgent{instances: map[string][]int{}} }

// install records filename as installed with the given instance device IDs.
func (f *fakeAgent) install(filename string, ids ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.instances[filename] = ids
}

func (f *fakeAgent) start(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"ok":true,"agentVersion":"0.1.0","protocol":7,"capabilities":["deploy","driver-state"]}`)
	})
	mux.HandleFunc("/deploy", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		io.WriteString(w, `{"state":"staged","step":"driver written to the controller","terminal":false}
{"state":"confirmed","step":"driver restarted","terminal":true}
`)
	})
	mux.HandleFunc("/driver-state", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		ids := f.instances[r.URL.Query().Get("driver")]
		f.mu.Unlock()
		body, _ := json.Marshal(map[string]any{"ok": true, "installed": len(ids) > 0, "deviceCount": len(ids), "deviceIds": ids})
		w.Write(body)
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// setupAgentEnv isolates config and cache in *separate* temp dirs (so clearing
// the cache never touches credentials/context), points the agent at srv, and
// records a logged-in user with a selected org + device.
func setupAgentEnv(t *testing.T, srv *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	t.Setenv("DRIVERFORGE_CREDENTIALS_BACKEND", "file")
	t.Setenv("DRIVERFORGE_AUTH_URL", "https://auth.example.test")
	t.Setenv("DRIVERFORGE_AGENT_INSECURE", "1")
	if err := auth.Save(auth.Credentials{AccessToken: "tok", Expiry: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(srv.URL)
	t.Setenv("DRIVERFORGE_AGENT_PORT", u.Port())
	if err := orgctx.SetCurrent(orgctx.Org{ID: "o1", Name: "Org"}); err != nil {
		t.Fatal(err)
	}
	if err := orgctx.SetCurrentDevice(orgctx.Device{ID: "d1", Name: "Ctrl", OrgID: "o1", IP: u.Hostname()}); err != nil {
		t.Fatal(err)
	}
}

// writeDriverforgeConfig marks the project as initialised (ship commands and
// --increment require it).
func writeDriverforgeConfig(t *testing.T, projDir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(projDir, ".driverforge"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := `{"schema":1,"org":"test-org","project":{"slug":"test","name":"Test"},"sdkVersion":"1.0.0","buildTargets":[],"entry":"driver.lua","versioning":"integer"}`
	if err := os.WriteFile(filepath.Join(projDir, ".driverforge", "config.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeBuildableProject lays out a minimal driver project without .driverforge/.
func writeBuildableProject(t *testing.T) string {
	t.Helper()
	projDir := t.TempDir()
	srcDir := filepath.Join(projDir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"driver.xml": xmlV1,
		"manifest.c4zproj": `<Driver type="c4z" name="test">
  <Items>
    <Item type="file" name="driver.xml"/>
    <Item type="file" name="driver.lua"/>
  </Items>
</Driver>`,
		"driver.lua": "print('x')",
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(srcDir, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return projDir
}

// Ship commands manage the driver's version, so they require an initialised
// project; plain build (and build alone) must keep working without one.
func TestShipCommandsRequireInitialisedProject(t *testing.T) {
	f := newFakeAgent()
	setupAgentEnv(t, f.start(t))
	projDir := writeBuildableProject(t) // deliberately no .driverforge/

	oldProjectDir, oldNoTUI := flagProjectDir, flagNoTUI
	flagProjectDir, flagNoTUI = projDir, true
	t.Cleanup(func() { flagProjectDir, flagNoTUI = oldProjectDir, oldNoTUI })

	for _, mk := range []struct {
		name string
		cmd  func() *cobra.Command
	}{
		{"deploy", newDeployCmd},
	} {
		t.Run(mk.name, func(t *testing.T) {
			var out bytes.Buffer
			cmd := mk.cmd()
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{})
			err := cmd.ExecuteContext(context.Background())
			var ue *clierr.UserError
			if !errors.As(err, &ue) {
				t.Fatalf("error = %v, want a clierr.UserError", err)
			}
			if ue.Title != "Not set up for Driverforge" {
				t.Errorf("title = %q, want Not set up for Driverforge", ue.Title)
			}
		})
	}

	// Plain build must still work on the same uninitialised project.
	var out bytes.Buffer
	cmd := newBuildCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("plain build on an uninitialised project must work: %v", err)
	}
}

// --increment mutates the version, which needs the versioning decision made
// during init; without it the flag errors with a friendly card.
func TestBuildIncrementRequiresInitialisedProject(t *testing.T) {
	projDir := writeBuildableProject(t) // no .driverforge/

	oldProjectDir, oldNoTUI := flagProjectDir, flagNoTUI
	flagProjectDir, flagNoTUI = projDir, true
	t.Cleanup(func() { flagProjectDir, flagNoTUI = oldProjectDir, oldNoTUI })

	var out bytes.Buffer
	cmd := newBuildCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--increment"})
	err := cmd.ExecuteContext(context.Background())
	var ue *clierr.UserError
	if !errors.As(err, &ue) {
		t.Fatalf("error = %v, want a clierr.UserError", err)
	}
	if ue.Title != "Versioning not configured" {
		t.Errorf("title = %q, want Versioning not configured", ue.Title)
	}

	// With an initialised project the same invocation succeeds.
	writeDriverforgeConfig(t, projDir)
	out.Reset()
	cmd = newBuildCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--increment"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("build --increment on an initialised project: %v\n%s", err, out.String())
	}
	src, _ := os.ReadFile(filepath.Join(projDir, "src", "driver.xml"))
	if !strings.Contains(string(src), "<version>000002</version>") {
		t.Errorf("integer scheme should bump 000001 -> 000002 and persist:\n%s", src)
	}
}

// --version is the driverpackager escape hatch for build scripts: it supplies
// the version explicitly, so it must work with no .driverforge/config.json (unlike
// --increment, which needs the init-time versioning decision).
func TestBuildVersionFlagWorksUninitialised(t *testing.T) {
	projDir := writeBuildableProject(t) // no .driverforge/

	oldProjectDir, oldNoTUI := flagProjectDir, flagNoTUI
	flagProjectDir, flagNoTUI = projDir, true
	t.Cleanup(func() { flagProjectDir, flagNoTUI = oldProjectDir, oldNoTUI })

	outDir := filepath.Join(t.TempDir(), "artifacts")
	var out bytes.Buffer
	cmd := newBuildCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--version", "2026070501", "-o", outDir})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("build --version on an uninitialised project: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(outDir, "test.c4z")); err != nil {
		t.Fatalf("artifact not in --output-dir: %v", err)
	}
	src, _ := os.ReadFile(filepath.Join(projDir, "src", "driver.xml"))
	if !strings.Contains(string(src), "<version>2026070501</version>") {
		t.Errorf("source driver.xml not stamped:\n%s", src)
	}

	// --version and --increment are mutually exclusive.
	out.Reset()
	cmd = newBuildCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--version", "1", "--increment"})
	if err := cmd.ExecuteContext(context.Background()); err == nil {
		t.Fatal("expected mutual-exclusion error for --version + --increment")
	}
}

// A config predating the versioning field can't bump: deploy (which always
// bumps) errors with the re-run-init card rather than guessing a scheme.
func TestDeployRequiresVersioningScheme(t *testing.T) {
	projDir := writeBuildableProject(t)
	// Initialised, but no versioning field (an older config).
	if err := os.MkdirAll(filepath.Join(projDir, ".driverforge"), 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := `{"schema":1,"org":"o","project":{"slug":"p","name":"P"},"sdkVersion":"1.0.0","buildTargets":[],"entry":"driver.lua"}`
	if err := os.WriteFile(filepath.Join(projDir, ".driverforge", "config.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	oldProjectDir, oldNoTUI := flagProjectDir, flagNoTUI
	flagProjectDir, flagNoTUI = projDir, true
	t.Cleanup(func() { flagProjectDir, flagNoTUI = oldProjectDir, oldNoTUI })

	var out bytes.Buffer
	cmd := newDeployCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{})
	err := cmd.ExecuteContext(context.Background())
	var ue *clierr.UserError
	if !errors.As(err, &ue) {
		t.Fatalf("error = %v, want a clierr.UserError", err)
	}
	if ue.Title != "Versioning not configured" {
		t.Errorf("title = %q, want Versioning not configured", ue.Title)
	}
}

// The date scheme stamps today's first slot (or the next), persisted to source.
func TestBuildIncrementDateScheme(t *testing.T) {
	projDir := writeBuildableProject(t)
	writeDriverforgeConfig(t, projDir)
	// Switch the scheme to date.
	cfgPath := filepath.Join(projDir, ".driverforge", "config.json")
	data, _ := os.ReadFile(cfgPath)
	patched := strings.Replace(string(data), `"versioning":"integer"`, `"versioning":"date"`, 1)
	if err := os.WriteFile(cfgPath, []byte(patched), 0o644); err != nil {
		t.Fatal(err)
	}

	oldProjectDir, oldNoTUI := flagProjectDir, flagNoTUI
	flagProjectDir, flagNoTUI = projDir, true
	t.Cleanup(func() { flagProjectDir, flagNoTUI = oldProjectDir, oldNoTUI })

	var out bytes.Buffer
	cmd := newBuildCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--increment"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("build --increment with date scheme: %v\n%s", err, out.String())
	}
	want := time.Now().Format("20060102") + "01"
	src, _ := os.ReadFile(filepath.Join(projDir, "src", "driver.xml"))
	if !strings.Contains(string(src), "<version>"+want+"</version>") {
		t.Errorf("date scheme should stamp %s:\n%s", want, src)
	}
}
