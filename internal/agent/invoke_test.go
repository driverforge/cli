package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"testing"
)

func TestInvokeSendsOneAuthenticatedTarget(t *testing.T) {
	stubLogin(t)
	for _, tc := range []struct {
		name string
		call DriverInvocation
		body string
	}{
		{"call", DriverInvocation{Kind: InvocationCall, Name: "ExecuteCommand", Args: []any{"START", map[string]any{"MODE": "eco"}}}, `{"kind":"call","name":"ExecuteCommand","args":["START",{"MODE":"eco"}]}`},
		{"call without arguments", DriverInvocation{Kind: InvocationCall, Name: "RefreshStations"}, `{"kind":"call","name":"RefreshStations"}`},
		{"property", DriverInvocation{Kind: InvocationProperty, Name: "Label"}, `{"kind":"property","name":"Label","value":""}`},
		{"connection", DriverInvocation{Kind: InvocationConnection, Binding: 6001, Address: "192.168.1.20", Ports: []ConnectionPort{{Number: 23, Type: "TCP", Connect: true}, {Number: 9131}}},
			`{"kind":"connection","binding":6001,"address":"192.168.1.20","ports":[{"number":23,"type":"TCP","connect":true},{"number":9131,"connect":false}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fakeAgent(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/invoke" {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				for name, want := range map[string]string{
					"Authorization": "Bearer tok", "Content-Type": "application/json",
					"X-Driver-Filename": "example.c4z", "X-Driver-Device": "42",
				} {
					if got := r.Header.Get(name); got != want {
						t.Errorf("%s = %q, want %q", name, got, want)
					}
				}
				var got, want any
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Errorf("decode request: %v", err)
				}
				if err := json.Unmarshal([]byte(tc.body), &want); err != nil {
					t.Errorf("decode fixture: %v", err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("body = %#v, want %#v", got, want)
				}
				w.WriteHeader(http.StatusAccepted)
				io.WriteString(w, `{"ok":true,"traceId":"abcdabcd123456789abcdef012345678"}`)
			})

			trace, err := c.Invoke(context.Background(), "example.c4z", "42", tc.call)
			if err != nil || trace != "abcdabcd123456789abcdef012345678" {
				t.Fatalf("Invoke = %q, %v", trace, err)
			}
		})
	}
}

func TestInvokeRejectsUnspecifiedTarget(t *testing.T) {
	c := &Client{}
	for _, target := range [][2]string{{"", "42"}, {"example.c4z", ""}, {"example.c4z", "0"}, {"example.c4z", "42,43"}} {
		_, err := c.Invoke(context.Background(), target[0], target[1], DriverInvocation{Kind: InvocationCall, Name: "ExecuteCommand", Args: []any{"START"}})
		if Code(err) != "bad_request" {
			t.Errorf("target %q: want bad_request, got %v", target, err)
		}
	}
}

func TestInvokeRejectsIncompleteConnection(t *testing.T) {
	c := &Client{}
	for _, call := range []DriverInvocation{
		{Kind: InvocationConnection, Address: "192.168.1.20"},
		{Kind: InvocationConnection, Binding: 6001, Address: " "},
	} {
		if _, err := c.Invoke(context.Background(), "example.c4z", "42", call); Code(err) != "bad_request" {
			t.Errorf("%+v: want bad_request, got %v", call, err)
		}
	}
}

func TestInvokePreservesAgentDenial(t *testing.T) {
	stubLogin(t)
	c := fakeAgent(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"ok":false,"error":"invocation_disabled"}`)
	})
	_, err := c.Invoke(context.Background(), "example.c4z", "42", DriverInvocation{Kind: InvocationCall, Name: "ExecuteCommand", Args: []any{"START"}})
	if Code(err) != "invocation_disabled" {
		t.Fatalf("want invocation_disabled, got %v", err)
	}
}

func TestReadDriverSnapshot(t *testing.T) {
	stubLogin(t)
	c := fakeAgent(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/invoke" || r.Header.Get("X-Driver-Device") != "42" {
			t.Errorf("unexpected state request: %s %s", r.Method, r.URL.Path)
		}
		var request map[string]string
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request["kind"] != "state" {
			t.Errorf("state request = %v, err = %v", request, err)
		}
		io.WriteString(w, `{"ok":true,"state":{"properties":{"Label":"Bench"},"variables":{"1":{"value":true}}}}`)
	})
	got, err := c.ReadDriverSnapshot(context.Background(), "example.c4z", "42")
	if err != nil || string(got.Properties) != `{"Label":"Bench"}` || string(got.Variables) != `{"1":{"value":true}}` {
		t.Fatalf("snapshot = %+v, err = %v", got, err)
	}
}

func TestReadDriverSnapshotEmptyTablesAreObjects(t *testing.T) {
	stubLogin(t)
	c := fakeAgent(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"ok":true,"state":{"properties":[ ],"variables":[]}}`)
	})
	got, err := c.ReadDriverSnapshot(context.Background(), "example.c4z", "42")
	if err != nil || string(got.Properties) != `{}` || string(got.Variables) != `{}` {
		t.Fatalf("snapshot = %s %s, err = %v", got.Properties, got.Variables, err)
	}
}
