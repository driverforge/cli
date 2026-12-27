package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/driverforge/cli/internal/agent"
	"github.com/driverforge/cli/internal/project"
)

func TestScenarioDriverFileIsTheProjectsDeployedFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `<Driver type="c4z" name="acme-tv" squishLua="true"><Items><Item type="file" name="driver.xml"/></Items></Driver>`
	if err := os.WriteFile(filepath.Join(src, "manifest.c4zproj"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	proj, err := project.Locate(dir)
	if err != nil {
		t.Fatal(err)
	}
	for configuration, want := range map[string]string{"": "acme-tv.c4z", "mock": "acme-tv-mock.c4z"} {
		if got := projectDriverFile(proj, configuration); got != want {
			t.Errorf("configuration %q: %s, want %s", configuration, got, want)
		}
	}
}

func TestScenarioUsesTheOneInstalledInstance(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		id         int
		code       string
	}{
		{"one", `{"ok":true,"installed":true,"deviceCount":1,"deviceIds":[412]}`, 412, ""},
		{"several", `{"ok":true,"installed":true,"deviceCount":2,"deviceIds":[412,415]}`, 0, codeInputRequired},
		{"none", `{"ok":true,"installed":false,"deviceCount":0}`, 0, agent.CodeNotInstalled},
		{"older agent", `{"ok":true,"installed":true,"deviceCount":1}`, 0, codeInputRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/driver-state" || r.URL.Query().Get("driver") != "acme-tv.c4z" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			setupAgentEnv(t, srv)
			id, err := installedInstance(context.Background(), agent.New(srv.URL, ""), "acme-tv.c4z")
			code := errCode(err)
			var ce *cmdErr
			if errors.As(err, &ce) {
				code = ce.Code
				if tc.name == "several" && !reflect.DeepEqual(ce.Details["driver_ids"], []int{412, 415}) {
					t.Errorf("details = %v", ce.Details)
				}
			}
			if id != tc.id || code != tc.code {
				t.Errorf("id %d, err %v (%s); want %d, %q", id, err, code, tc.id, tc.code)
			}
		})
	}
}
