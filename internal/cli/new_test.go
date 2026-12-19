package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

func serveTemplates(t *testing.T, entries map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader,
		PAXRecords: map[string]string{"comment": "7fd1a60b01f91b314f59955a4e4d4e80d8edf11d"},
	}); err != nil {
		t.Fatal(err)
	}
	for name, body := range entries {
		tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))})
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(buf.Bytes()) }))
	t.Cleanup(srv.Close)
	t.Setenv("DRIVERFORGE_TEMPLATES_BASE_URL", srv.URL)
}

func TestNewNoInit(t *testing.T) {
	serveTemplates(t, map[string]string{
		"r-main/driver/template.json":     `{"variables":{"vendor":{"default":"Acme"}}}`,
		"r-main/driver/src/driver.xml":    "<devicedata><name>${title}</name></devicedata>",
		"r-main/driver/src/${id}.c4zproj": "proj ${title}",
		"r-main/driver/src/driver.lua":    "-- ${name} by ${vendor}",
	})
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	doc, err := runNew(t.Context(), &out, "my-pool-pump", newOpts{repo: "o/r", noInit: true, set: map[string]string{"vendor": "Zed"}, compatibility: compatibilityFlags{minimumOS: "3.4.2"}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join("my-pool-pump", "src", "driver.lua"))
	if err != nil || string(got) != "-- my-pool-pump by Zed" {
		t.Fatalf("driver.lua = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join("my-pool-pump", "src", "my_pool_pump.c4zproj")); err != nil {
		t.Error(err)
	}
	if doc.Init != nil || len(doc.Files) != 4 {
		t.Errorf("doc = %+v", doc)
	}
	cfg, err := driverforgeconfig.Load("my-pool-pump")
	if err != nil || cfg == nil || cfg.Template == nil {
		t.Fatalf("config = %+v, %v", cfg, err)
	}
	xml, _ := os.ReadFile(filepath.Join("my-pool-pump", "src", "driver.xml"))
	if compat, err := driverxml.ReadCompatibility(xml); err != nil || compat.MinimumOS != "3.4.2" {
		t.Errorf("scaffold driver.xml minimum = %+v, %v", compat, err)
	}
	provenance := cfg.Template
	if cfg.Initialised() || provenance.Source != "o/r" || provenance.Name != "driver" {
		t.Errorf("template identity = %+v", provenance)
	}
	if provenance.Version != "7fd1a60b01f91b314f59955a4e4d4e80d8edf11d" {
		t.Errorf("template revision = %s", provenance.Version)
	}
	if provenance.Variables["vendor"] != "Zed" || provenance.Variables["title"] != "My Pool Pump" || provenance.Variables["year"] == "" {
		t.Errorf("template provenance = %+v", provenance)
	}
	if _, err := runNew(t.Context(), &out, "my-pool-pump", newOpts{repo: "o/r", noInit: true}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second run should refuse an existing directory, got %v", err)
	}
}

func TestTemplateRenderWithValuesAndOverrides(t *testing.T) {
	serveTemplates(t, map[string]string{
		"r-main/template.json": `{
			"variables": {
				"enabled":{"type":"boolean","required":true},
				"modules":{"type":"multiselect","choices":["a","b"]},
				"vendor":{"required":true}
			},
			"files":{"out.tmpl":{"when":{"enabled":true}}}
		}`,
		"r-main/out.tmpl": "{{range .modules}}{{.}} {{end}}${vendor} ${id}",
	})
	dir := t.TempDir()
	values := filepath.Join(dir, "values.json")
	if err := os.WriteFile(values, []byte(`{"enabled":true,"modules":["a","b"],"vendor":"ignored"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DRIVERFORGE_OUTPUT", "json")
	t.Setenv("DRIVERFORGE_CREDENTIALS_BACKEND", "file")
	out, _, code := run(t, dir, "template", "render", "--repo", "o/r", "--values", values, "--set", "vendor=Acme", "--name", "My Driver", filepath.Join(dir, "render"))
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	files := decode(t, out)["files"].([]any)
	if len(files) != 1 || files[0] != "out" {
		t.Fatalf("files = %v", files)
	}
	body, err := os.ReadFile(filepath.Join(dir, "render", "out"))
	if err != nil || string(body) != "a b Acme my_driver" {
		t.Fatalf("rendered file = %q, %v", body, err)
	}
}
