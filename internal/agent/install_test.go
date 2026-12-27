package agent

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

func TestHealthDecodesControllerFields(t *testing.T) {
	c := fakeAgent(t, func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"ok":true,"agentVersion":"0.1.2","controllerVersion":"4.0.0.734549","controllerName":"core1","controllerMac":"00:0F:FF:9C:4F:48","protocol":4,"capabilities":[]}`)
	})
	h, err := c.Health(context.Background())
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if h.ControllerVersion != "4.0.0.734549" || h.ControllerName != "core1" || h.ControllerMac != "00:0F:FF:9C:4F:48" {
		t.Errorf("controller fields not decoded: %+v", h)
	}
}

func TestProjectTreeParsesHierarchy(t *testing.T) {
	stubLogin(t)
	c := fakeAgent(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/project-tree" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("project-tree should be authed: %q", r.Header.Get("Authorization"))
		}
		io.WriteString(w, `{"roots":[
			{"id":"site","name":"Home","type":"site","selectable":false,"children":[
				{"id":"lr","name":"Living Room","type":"room","selectable":true}
			]}
		]}`)
	})
	roots, err := c.ProjectTree(context.Background())
	if err != nil {
		t.Fatalf("ProjectTree: %v", err)
	}
	if len(roots) != 1 || roots[0].Name != "Home" {
		t.Fatalf("roots = %+v", roots)
	}
	if len(roots[0].Children) != 1 || !roots[0].Children[0].Selectable {
		t.Errorf("child room should be selectable: %+v", roots[0].Children)
	}
}

func TestProjectTreeErrorEnvelope(t *testing.T) {
	stubLogin(t)
	c := fakeAgent(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		io.WriteString(w, `{"error":"director_unreachable","message":"director is offline"}`)
	})
	_, err := c.ProjectTree(context.Background())
	if Code(err) != "director_unreachable" {
		t.Errorf("want director_unreachable code, got %v", err)
	}
}

// readParts returns each multipart form field's body by name.
func readParts(t *testing.T, r *http.Request) map[string]string {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		t.Fatalf("expected multipart body, got %q (%v)", r.Header.Get("Content-Type"), err)
	}
	parts := map[string]string{}
	mr := multipart.NewReader(r.Body, params["boundary"])
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			return parts
		}
		if err != nil {
			t.Fatalf("reading part: %v", err)
		}
		data, _ := io.ReadAll(part)
		parts[part.FormName()] = string(data)
	}
}

func TestInstallSendsMultipartAndStreams(t *testing.T) {
	stubLogin(t)
	var parts map[string]string
	var gotHash string
	c := fakeAgent(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/install" {
			t.Errorf("path = %s", r.URL.Path)
		}
		gotHash = r.Header.Get("X-Driver-Structural-Hash")
		parts = readParts(t, r)

		// Stream a confirmed install (same protocol as deploy).
		io.WriteString(w, `{"state":"staged","step":"writing driver","terminal":false}
{"state":"confirmed","step":"driver loaded in Living Room","version":"1.0.0","terminal":true}
`)
	})

	var steps []string
	req := InstallRequest{
		Filename:   "acme.c4z",
		Location:   "lr",
		Name:       "My Driver",
		Properties: map[string]string{"Host": "192.168.1.5"},
		C4z:        strings.NewReader("C4ZBYTES"),
	}
	res, terminal, err := c.Install(context.Background(), req, func(e DeployEvent) { steps = append(steps, e.Step) })
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !res.OK || terminal.State != StateConfirmed || terminal.Version != "1.0.0" {
		t.Errorf("result/terminal wrong: %+v / %+v", res, terminal)
	}
	if gotHash != "" {
		t.Errorf("install sent a structural hash: %q", gotHash)
	}
	if parts["driver"] != "C4ZBYTES" {
		t.Errorf("driver part = %q", parts["driver"])
	}
	var manifest installManifest
	if err := json.Unmarshal([]byte(parts["manifest"]), &manifest); err != nil {
		t.Fatalf("manifest %q: %v", parts["manifest"], err)
	}
	if manifest.Filename != req.Filename || manifest.Location != req.Location || manifest.Name != req.Name ||
		manifest.Properties["Host"] != "192.168.1.5" {
		t.Errorf("manifest = %+v", manifest)
	}
	if len(steps) != 2 || steps[0] != "writing driver" {
		t.Errorf("events not streamed: %v", steps)
	}
}

func TestInstallRejectionIsAgentError(t *testing.T) {
	stubLogin(t)
	c := fakeAgent(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":"location_invalid","message":"a driver of this type can't be added to that room"}`)
	})
	_, _, err := c.Install(context.Background(), InstallRequest{
		Filename: "acme.c4z", Location: "bad", Name: "X", C4z: strings.NewReader("z"),
	}, nil)
	if Code(err) != "location_invalid" {
		t.Errorf("want location_invalid, got %v", err)
	}
}
