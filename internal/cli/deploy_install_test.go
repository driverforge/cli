package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/driverforge/cli/internal/agent"
	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/orgctx"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

const projectTreeJSON = `{"roots":[{"id":"1","name":"Home","type":"site","selectable":false,"children":[
  {"id":"2","name":"Main","type":"floor","selectable":false,"children":[
    {"id":"10","name":"Kitchen","type":"room","selectable":true},
    {"id":"11","name":"Office","type":"room","selectable":true}]},
  {"id":"3","name":"Upstairs","type":"floor","selectable":false,"children":[
    {"id":"12","name":"Office","type":"room","selectable":true}]}]}]}`

func testLocations(t *testing.T) []installLocation {
	t.Helper()
	var env struct{ Roots []agent.ProjectNode }
	if err := json.Unmarshal([]byte(projectTreeJSON), &env); err != nil {
		t.Fatal(err)
	}
	return installLocations(env.Roots)
}

func TestInstallLocationsListsOnlySelectableWithPaths(t *testing.T) {
	got := testLocations(t)
	want := []installLocation{
		{ID: "10", Path: "Home/Main/Kitchen", Type: "room"},
		{ID: "11", Path: "Home/Main/Office", Type: "room"},
		{ID: "12", Path: "Home/Upstairs/Office", Type: "room"},
	}
	if len(got) != len(want) {
		t.Fatalf("locations = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("location %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestMatchInstallLocation(t *testing.T) {
	locations := testLocations(t)
	for query, wantID := range map[string]string{
		"10":                   "10",
		"kitchen":              "10",
		"Home/Upstairs/Office": "12",
		"home/main/office":     "11",
	} {
		got, err := matchInstallLocation(locations, query)
		if err != nil || got.ID != wantID {
			t.Errorf("match %q = %+v, %v; want id %s", query, got, err, wantID)
		}
	}
}

func TestMatchInstallLocationAsksForAnotherChoice(t *testing.T) {
	locations := testLocations(t)
	for query, wantPaths := range map[string][]string{
		"Office": {"Home/Main/Office", "Home/Upstairs/Office"},
		"Garage": {"Home/Main/Kitchen", "Home/Main/Office", "Home/Upstairs/Office"},
	} {
		_, err := matchInstallLocation(locations, query)
		var ce *cmdErr
		if !errors.As(err, &ce) || ce.Code != codeInputRequired {
			t.Fatalf("match %q: want input_required, got %v", query, err)
		}
		listed, _ := ce.Details["locations"].([]installLocation)
		if len(listed) != len(wantPaths) {
			t.Fatalf("match %q listed %+v, want %v", query, listed, wantPaths)
		}
		for i, p := range wantPaths {
			if listed[i].Path != p {
				t.Errorf("match %q listed %q at %d, want %q", query, listed[i].Path, i, p)
			}
		}
		if ce.Details["flag"] != "location" || !strings.Contains(ce.Hint, "--location") {
			t.Errorf("match %q should name --location: %+v", query, ce)
		}
	}
}

func TestInstallPropertyValues(t *testing.T) {
	low, high := 1, 10
	props := []driverxml.Property{
		{Name: "Enabled", Type: driverxml.TypeBool},
		{Name: "Mode", Type: driverxml.TypeList, Items: []string{"Fast", "Slow"}},
		{Name: "Zone", Type: driverxml.TypeRangedInteger, Min: &low, Max: &high},
		{Name: "Host", Type: driverxml.TypeString},
		{Name: "Status", Type: driverxml.TypeString, ReadOnly: true},
	}
	got, err := installPropertyValues(props, `{"Enabled": true, "Mode": "Slow", "Zone": 3, "Host": "10.0.0.5=x", "==== Heading ====": "x"}`)
	if err == nil {
		t.Fatal("a property driver.xml doesn't declare was accepted")
	}
	props = append(props, driverxml.Property{Name: "==== Heading ====", Type: driverxml.TypeString})
	got, err = installPropertyValues(props, `{"Enabled": true, "Mode": "Slow", "Zone": 3, "Host": "10.0.0.5=x", "==== Heading ====": "x"}`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Enabled": "True", "Mode": "Slow", "Zone": "3", "Host": "10.0.0.5=x", "==== Heading ====": "x"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("only the named properties are sent: %v", got)
	}

	for _, bad := range []string{`Host=x`, `[]`, `null`, `{"Host": "a"} {}`, `{"Host": null}`, `{"Host": {"a": 1}}`,
		`{"Status": "on"}`, `{"Missing": 1}`, `{"Enabled": "maybe"}`, `{"Mode": "Medium"}`, `{"Zone": 11}`, `{"Zone": "two"}`} {
		_, err := installPropertyValues(props, bad)
		var ce *cmdErr
		if !errors.As(err, &ce) || ce.Code != codeUsage || !clierr.IsUser(err) {
			t.Errorf("--properties %s: want a usage error, got %v", bad, err)
		}
	}
	if got, err := installPropertyValues(props, ""); err != nil || len(got) != 0 {
		t.Errorf("no --properties = %v, %v", got, err)
	}
}

// fakeInstallAgent serves the project tree and an install that streams a
// confirmed restart, recording the install's manifest.
func fakeInstallAgent(t *testing.T) (*agent.Client, *map[string]any) {
	t.Helper()
	manifest := map[string]any{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/project-tree":
			io.WriteString(w, projectTreeJSON)
		case "/install":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("install body: %v", err)
			}
			_ = json.Unmarshal([]byte(r.FormValue("manifest")), &manifest)
			io.WriteString(w, `{"state":"staged","step":"driver written to the controller","terminal":false}
{"state":"confirmed","step":"driver restarted","version":"000001","terminal":true}
`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	setupSyncEnv(t, srv)
	return agent.New(srv.URL, ""), &manifest
}

func TestInstallPlainAddsTheDriverFromFlags(t *testing.T) {
	cl, manifest := fakeInstallAgent(t)
	c4zPath := filepath.Join(t.TempDir(), "test.c4z")
	writeC4z(t, c4zPath, xmlV1, "print('lua')")

	var out bytes.Buffer
	answers := installAnswers{offered: true, location: "Kitchen"}
	state, err := installPlain(context.Background(), &out, cl, orgctx.Device{ID: "d1", Name: "Ctrl"}, answers, c4zPath, "test.c4z", "h", "000001")
	if err != nil {
		t.Fatalf("installPlain: %v", err)
	}
	if !deployConfirmed(state) {
		t.Errorf("state = %q, want confirmed", state)
	}
	m := *manifest
	if m["location"] != "10" || m["name"] != "Test" || m["filename"] != "test.c4z" {
		t.Errorf("manifest = %v, want location 10, driver.xml's name, test.c4z", m)
	}
	if !strings.Contains(out.String(), "Adding Test to Home/Main/Kitchen on Ctrl") {
		t.Errorf("transcript:\n%s", out.String())
	}
}

func TestInstallWithoutLocationListsTheLocations(t *testing.T) {
	cl, manifest := fakeInstallAgent(t)
	c4zPath := filepath.Join(t.TempDir(), "test.c4z")
	writeC4z(t, c4zPath, xmlV1, "print('lua')")

	_, err := installPlain(context.Background(), io.Discard, cl, orgctx.Device{ID: "d1", Name: "Ctrl"}, installAnswers{offered: true}, c4zPath, "test.c4z", "h", "")
	var ce *cmdErr
	if !errors.As(err, &ce) || ce.Code != codeInputRequired {
		t.Fatalf("want input_required, got %v", err)
	}
	if listed, _ := ce.Details["locations"].([]installLocation); len(listed) != 3 {
		t.Errorf("listed %+v, want the three rooms", listed)
	}
	if len(*manifest) != 0 {
		t.Errorf("nothing should be installed: %v", *manifest)
	}
}
