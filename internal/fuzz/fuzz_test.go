package fuzz

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// fakeLua writes an interpreter stand-in that checks its input and prints out.
func fakeLua(t *testing.T, out string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script interpreter")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "lua")
	script := "#!/bin/sh\ntest -f \"$1\" && grep -q '\"seeds\":\\[7\\]' \"$2\" || exit 3\ncat <<'JSON'\n" + out + "\nJSON\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunReadsSessions(t *testing.T) {
	want := Session{Seed: 7, Failures: []Finding{{Code: "fuzz_timers_piling", Message: "piling", Step: 51}}, Warnings: []Finding{}, Trace: []string{"1: advance 0ms"}}
	data, _ := json.Marshal(map[string]any{"sessions": []Session{want}})
	sessions, err := Run(context.Background(), Options{Lua: fakeLua(t, string(data)), Dir: t.TempDir(), Seeds: []int64{7}, Steps: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Seed != 7 || sessions[0].Failures[0].Code != "fuzz_timers_piling" || sessions[0].Trace[0] != "1: advance 0ms" {
		t.Fatalf("sessions = %+v", sessions)
	}
}

func TestRunReportsMissingHarness(t *testing.T) {
	lua := fakeLua(t, `{"setup_error":"harness_missing","message":"module 'driverforge.harness' not found"}`)
	_, err := Run(context.Background(), Options{Lua: lua, Dir: t.TempDir(), Seeds: []int64{7}, Steps: 1})
	var missing ErrHarnessMissing
	if !errors.As(err, &missing) {
		t.Fatalf("err = %v", err)
	}
}

func TestScriptIsEmbedded(t *testing.T) {
	if len(script) == 0 {
		t.Fatal("fuzz.lua not embedded")
	}
}
