package driverforgeapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReplayEventSendsEditedArgumentsToGraph(t *testing.T) {
	stubLogin(t)
	invocation := json.RawMessage(`{"kind":"call","name":"ExecuteCommand","args":["STOP",{}]}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Query     string
			Variables map[string]json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("invalid request: %v", err)
		}
		if !strings.Contains(request.Query, "replayEvent") {
			t.Errorf("query = %q, want replayEvent", request.Query)
		}
		want := map[string]string{"projectId": `"project"`, "traceId": `"original"`, "invocation": string(invocation), "controller": "null"}
		for name, value := range want {
			if got := string(request.Variables[name]); got != value {
				t.Errorf("variable %s = %s, want %s", name, got, value)
			}
		}
		io.WriteString(w, `{"data":{"replayEvent":{"traceId":"new-trace"}}}`)
	}))
	defer server.Close()
	t.Setenv("DRIVERFORGE_GRAPH_URL", server.URL)

	got, err := New().ReplayEvent(context.Background(), "project", "original", "", invocation)
	if err != nil || got.TraceID != "new-trace" {
		t.Fatalf("ReplayEvent = %+v, %v", got, err)
	}
}

func TestReplayEventSendsTheChosenController(t *testing.T) {
	stubLogin(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Variables map[string]json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("invalid request: %v", err)
		}
		if string(request.Variables["controller"]) != `"000FFF9B744C"` {
			t.Errorf("controller = %s", request.Variables["controller"])
		}
		io.WriteString(w, `{"data":{"replayEvent":{"traceId":"new-trace","controller":"000FFF9B744C","deviceId":77}}}`)
	}))
	defer server.Close()
	t.Setenv("DRIVERFORGE_GRAPH_URL", server.URL)

	got, err := New().ReplayEvent(context.Background(), "project", "original", "000FFF9B744C", nil)
	if err != nil || got.Controller != "000FFF9B744C" || got.DeviceID != 77 {
		t.Fatalf("ReplayEvent = %+v, %v", got, err)
	}
}
