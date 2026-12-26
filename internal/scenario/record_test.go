package scenario

import (
	"strings"
	"testing"
	"time"
)

func TestRecordTurnsCallsIntoAScenario(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	proxy := func(at time.Duration, trace, name string, params map[string]any) RecordedCall {
		return RecordedCall{At: t0.Add(at), TraceID: trace, Kind: "call", Name: "ReceivedFromProxy", Status: "ok",
			Args: []any{float64(5001), name, params}}
	}
	rec, err := Record("Browse and play", []RecordedCall{
		proxy(95*time.Second, "", "PAUSE", map[string]any{"NAVID": "nav-77f0a1", "SEQ": "13"}),
		proxy(0, "4f2a9c1b0d3e4f5a6b7c8d9e0f1a2b3c", "BROWSE", map[string]any{"NAVID": "nav-77f0a1", "SEQ": "12", "PATH": "/favourites"}),
		proxy(time.Second, "", "PLAY_STATION", map[string]any{"STATION": "9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d", "VOLUME": float64(30)}),
		{At: t0.Add(96 * time.Second), Kind: "call", Name: "ExecuteCommand", Args: []any{"REFRESH"}, Status: "error"},
		{At: t0.Add(97 * time.Second), Kind: "call", Name: "OnTimerExpired", Args: []any{float64(7)}, Status: "ok"},
		{At: t0.Add(98 * time.Second), Kind: "property", Name: "Poll Interval", Status: "ok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	y := string(rec.YAML)
	for _, want := range []string{
		"name: Browse and play",
		`navid: "nav-77f0a1"`,
		`seq: "12"`,
		`seq_2: "13"`,
		`station: "9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`,
		`- call: {function: ReceivedFromProxy, args: [5001, "BROWSE", {NAVID: "${navid}", PATH: "/favourites", SEQ: "${seq}"}]}`,
		`VOLUME: 30`,
		"- wait: 1m34s",
		`- call: {function: ExecuteCommand, args: ["REFRESH"]}`,
		"expect: {status: error}",
		`- call: {function: OnTimerExpired, args: [7]}`,
		"# Recorded from 4f2a9c1b0d3e4f5a6b7c8d9e0f1a2b3c",
		`value: "${poll_interval_value}"`,
	} {
		if !strings.Contains(y, want) {
			t.Errorf("recording lacks %q:\n%s", want, y)
		}
	}
	if strings.Index(y, "BROWSE") > strings.Index(y, "PAUSE") {
		t.Error("steps aren't in the order the calls were made")
	}
	if strings.Count(y, "- wait:") != 1 {
		t.Errorf("a gap under %v became a wait:\n%s", MinRecordedWait, y)
	}
	if rec.Steps != 7 {
		t.Errorf("steps = %d", rec.Steps)
	}
}

func TestRecordReplaysPropertyChangesFromTheirStartingValues(t *testing.T) {
	str := func(s string) *string { return &s }
	t0 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	rec, err := Record("Change settings", []RecordedCall{
		{At: t0, Kind: "property", Name: "Log Level", Value: str("Debug"), From: str("Info"), Status: "ok"},
		{At: t0.Add(time.Second), Kind: "property", Name: "Log Level", Value: str("Trace"), From: str("Debug"), Status: "ok"},
		{At: t0.Add(2 * time.Second), Kind: "property", Name: "Token", Value: str("9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"), Status: "ok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	y := string(rec.YAML)
	for _, want := range []string{
		"# Start Log Level from its value when the recording began.",
		`- set: {property: Log Level, value: "Info"}`,
		`- set: {property: Log Level, value: "Debug"}`,
		`- set: {property: Log Level, value: "Trace"}`,
		`token_value: "9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`,
		`- set: {property: Token, value: "${token_value}"}`,
	} {
		if !strings.Contains(y, want) {
			t.Errorf("recording lacks %q:\n%s", want, y)
		}
	}
	if strings.Count(y, "Start ") != 1 {
		t.Errorf("want one starting value, for Log Level only:\n%s", y)
	}
	if strings.Index(y, `value: "Info"`) > strings.Index(y, `value: "Debug"`) {
		t.Errorf("the starting value isn't first:\n%s", y)
	}
	if strings.Contains(y, "wasn't recorded") {
		t.Errorf("recorded values were left as placeholders:\n%s", y)
	}
}

func TestRecordSetsAConnection(t *testing.T) {
	address := "10.0.0.5"
	rec, err := Record("Point at the device", []RecordedCall{
		{At: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC), Kind: "connection", Name: "Device Control", Value: &address, Status: "ok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := `- set: {connection: Device Control, address: "10.0.0.5"}`; !strings.Contains(string(rec.YAML), want) {
		t.Errorf("recording lacks %q:\n%s", want, rec.YAML)
	}
}
