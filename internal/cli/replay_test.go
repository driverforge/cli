package cli

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeapi"
)

func TestReplayRequiresExplicitPreviewOrConfirmation(t *testing.T) {
	for _, args := range [][]string{
		{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--preview", "--confirm"},
		{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--preview", "--invocation", "{}"},
		{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--confirm", "--invocation", "[]"},
		{"invalid", "--confirm"},
	} {
		cmd := newReplayCmd()
		cmd.SetArgs(args)
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		if err := cmd.Execute(); err == nil {
			t.Fatalf("accepted invalid replay arguments %q", args)
		}
	}
}

func TestReplayWorksWithoutPermissionToListDeployableDevices(t *testing.T) {
	graph := (&fakeGraph{}).handler(t)
	telemetryEnvWithHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read Graph request: %v", err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case bytes.Contains(body, []byte("deployableDevices")):
			io.WriteString(w, `{"errors":[{"message":"Missing permission: edit"}]}`)
		case bytes.Contains(body, []byte("eventReplayPreview")):
			io.WriteString(w, `{"data":{"eventReplayPreview":{"controller":"000FFF9BB74C","deviceId":42,"defaults":{"kind":"call","name":"ExecuteCommand","args":["START",{}]}}}}`)
		case bytes.Contains(body, []byte("replayEvent")):
			io.WriteString(w, `{"data":{"replayEvent":{"traceId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}}}`)
		default:
			r.Body = io.NopCloser(bytes.NewReader(body))
			graph(w, r)
		}
	}))
	for _, tc := range []struct{ flag, output string }{
		{"--preview", "START"},
		{"--confirm", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
	} {
		cmd := newReplayCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs([]string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--org", "acme", "--project", "smart-tv", tc.flag})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%s: %v", tc.flag, err)
		}
		if !strings.Contains(out.String(), tc.output) {
			t.Errorf("%s did not return %q: %s", tc.flag, tc.output, out.String())
		}
	}
}

func TestMatchReplayTarget(t *testing.T) {
	targets := []driverforgeapi.ReplayTarget{
		{Controller: "000FFF9C4F48", Name: "Lab", Hostname: "core1"},
		{Controller: "02:DF:45:1F:72:76", Name: "Showroom", Hostname: "ea5"},
		{Controller: "000FFF9B744C", Name: "core3", Hostname: "core3"},
	}
	for query, want := range map[string]string{
		"lab":               "000FFF9C4F48",
		"CORE1":             "000FFF9C4F48",
		"00:0f:ff:9c:4f:48": "000FFF9C4F48",
		"02df451f7276":      "02:DF:45:1F:72:76",
		"core3":             "000FFF9B744C",
	} {
		got, err := matchReplayTarget(targets, query)
		if err != nil || got != want {
			t.Errorf("matchReplayTarget(%q) = %q, %v; want %q", query, got, err, want)
		}
	}

	_, err := matchReplayTarget(targets, "kitchen")
	var ue *clierr.UserError
	if !errors.As(err, &ue) || ue.Code != codeDeviceNotFound || !strings.Contains(ue.Hint, "Showroom (02:DF:45:1F:72:76)") {
		t.Errorf("unknown device: %v", err)
	}
	// A prefix of an id is not that id.
	if _, err := matchReplayTarget(targets, "000FFF"); err == nil {
		t.Error("matched a partial id")
	}
	dupes := append(targets, driverforgeapi.ReplayTarget{Controller: "000FFF001122", Name: "Lab"})
	if _, err := matchReplayTarget(dupes, "lab"); !errors.As(err, &ue) || ue.Code != codeContextAmbiguous {
		t.Errorf("ambiguous name: %v", err)
	}
}

func TestReplayOnAnotherDevice(t *testing.T) {
	graph := (&fakeGraph{}).handler(t)
	var previewed, replayed []byte
	telemetryEnvWithHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case bytes.Contains(body, []byte("eventReplayTargets")):
			io.WriteString(w, `{"data":{"eventReplayTargets":[{"controller":"000FFF9BB74C","name":"Lab","hostname":"core1"},{"controller":"000FFF9B744C","name":"Showroom","hostname":"core3"}]}}`)
		case bytes.Contains(body, []byte("eventReplayPreview")):
			previewed = body
			io.WriteString(w, `{"data":{"eventReplayPreview":{"controller":"000FFF9B744C","deviceId":77,"defaults":{"kind":"call","name":"ExecuteCommand","args":["START",{}]}}}}`)
		case bytes.Contains(body, []byte("replayEvent")):
			replayed = body
			io.WriteString(w, `{"data":{"replayEvent":{"traceId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","controller":"000FFF9B744C","deviceId":77}}}`)
		default:
			r.Body = io.NopCloser(bytes.NewReader(body))
			graph(w, r)
		}
	}))
	for _, flag := range []string{"--preview", "--confirm"} {
		cmd := newReplayCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs([]string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--org", "acme", "--project", "smart-tv", "--device", "core3", flag})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%s: %v", flag, err)
		}
		if !strings.Contains(out.String(), "000FFF9B744C") {
			t.Errorf("%s did not name the chosen controller: %s", flag, out.String())
		}
	}
	for name, body := range map[string][]byte{"preview": previewed, "replay": replayed} {
		if !bytes.Contains(body, []byte(`"controller":"000FFF9B744C"`)) {
			t.Errorf("%s did not send the chosen controller: %s", name, body)
		}
	}
}

func TestReplayErrPassesOnGraphRefusals(t *testing.T) {
	for message, code := range map[string]string{
		"This project's driver has not reported from that controller, so it cannot be replayed there.": codeDeviceNotFound,
		"That controller is not an active device in this organization.":                                codeDeviceNotFound,
		"This event does not identify a supported callback and driver instance.":                       codeEntryNotFound,
		"You do not have permission to replay events in this project.":                                 codeForbidden,
		"This controller already has a replay waiting.":                                                "",
	} {
		err := replayErr(&driverforgeapi.GraphError{Message: message, Code: "INTERNAL_SERVER_ERROR"})
		var ue *clierr.UserError
		if !errors.As(err, &ue) || ue.Message != message || ue.Code != code {
			t.Errorf("%q -> %#v", message, err)
		}
	}
	unavailable := &driverforgeapi.GraphError{Message: "Replay is temporarily unavailable.", Code: "INTERNAL_SERVER_ERROR"}
	var ue *clierr.UserError
	if errors.As(replayErr(unavailable), &ue) {
		t.Error("a server failure was presented as a refusal")
	}
}
