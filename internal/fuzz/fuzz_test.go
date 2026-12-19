package fuzz

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/driverforge/cli/internal/proxyrules"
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

func TestRunReadsRuns(t *testing.T) {
	want := Result{Seed: 7, Failures: []Finding{{Code: "fuzz_timers_piling", Message: "piling", Step: 51}}, Warnings: []Finding{}, Trace: []string{"1: advance 0ms"}}
	data, _ := json.Marshal(map[string]any{"runs": []Result{want}})
	runs, err := Run(context.Background(), Options{Lua: fakeLua(t, string(data)), Dir: t.TempDir(), Seeds: []int64{7}, Steps: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].Seed != 7 || runs[0].Failures[0].Code != "fuzz_timers_piling" || runs[0].Trace[0] != "1: advance 0ms" {
		t.Fatalf("runs = %+v", runs)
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

// TestRunFindsTheSeededBugs runs the real fuzzer on a driver with a bug for
// each kind of input. It needs Lua 5.1 with Harness, so it runs only when
// DRIVERFORGE_TEST_LUA names that interpreter.
func TestRunFindsTheSeededBugs(t *testing.T) {
	lua := os.Getenv("DRIVERFORGE_TEST_LUA")
	if lua == "" {
		t.Skip("set DRIVERFORGE_TEST_LUA to a Lua 5.1 with Harness installed")
	}
	dir, err := filepath.Abs("testdata/buggy")
	if err != nil {
		t.Fatal(err)
	}
	var rules []proxyrules.Rules
	data, err := os.ReadFile(filepath.Join(dir, "rules.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &rules); err != nil {
		t.Fatal(err)
	}
	runs, err := Run(context.Background(), Options{Lua: lua, Dir: dir, Driver: "src/driver.lua", XML: "src/driver.xml",
		FileName: "buggy.c4z", Seeds: []int64{1, 2, 3, 4}, Steps: 60, Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	ran := map[string]bool{}
	for _, s := range runs {
		if !s.Stats.Started || len(s.Stats.Commands) == 0 {
			t.Errorf("seed %d: stats = %+v", s.Seed, s.Stats)
		}
		for _, f := range append(s.Failures, s.Warnings...) {
			found[f.Code+" "+f.Callback] = true
		}
		for _, p := range s.Stats.Programming {
			ran[p] = true
		}
	}
	for _, want := range []string{
		"fuzz_driver_error ReceivedAsync",
		"fuzz_driver_error OnPropertyChanged",
		"fuzz_driver_error ExecuteCommand",
		"fuzz_condition_not_boolean ",
	} {
		if !found[want] {
			t.Errorf("no %q finding; found %v", want, found)
		}
	}
	for _, want := range []string{"action RECONNECT", "command Set Fade", "property Mode", "conditional IS_FAST"} {
		if !ran[want] {
			t.Errorf("never ran %q; ran %v", want, ran)
		}
	}
	if ran["property Version"] {
		t.Error("set a read-only property")
	}
}

// TestRunStopsRunawayTimers fuzzes a driver whose every failed poll adds a
// repeating timer. Unchecked, the timers multiply until a run takes hours; the
// run must stop and report them instead.
func TestRunStopsRunawayTimers(t *testing.T) {
	lua := os.Getenv("DRIVERFORGE_TEST_LUA")
	if lua == "" {
		t.Skip("set DRIVERFORGE_TEST_LUA to a Lua 5.1 with Harness installed")
	}
	dir, err := filepath.Abs("testdata/runaway")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runs, err := Run(ctx, Options{Lua: lua, Dir: dir, Driver: "src/driver.lua", XML: "src/driver.xml",
		FileName: "runaway.c4z", Seeds: []int64{1, 2, 3}, Steps: 50})
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range runs {
		if len(run.Failures) != 1 || run.Failures[0].Code != "fuzz_timers_piling" {
			t.Errorf("seed %d: failures = %+v", run.Seed, run.Failures)
		}
	}
}

func TestWithUserRocksAddsTheUserTreeAfterExistingPaths(t *testing.T) {
	t.Setenv("HOME", "/home/dev")
	env := withUserRocks([]string{"PATH=/bin", "LUA_PATH=/opt/?.lua"})
	want := map[string]string{
		"LUA_PATH=/opt/?.lua;/home/dev/.luarocks/share/lua/5.1/?.lua;/home/dev/.luarocks/share/lua/5.1/?/init.lua": "",
		"LUA_CPATH=;;/home/dev/.luarocks/lib/lua/5.1/?.so":                                                         "",
		"PATH=/bin": "",
	}
	if len(env) != len(want) {
		t.Fatalf("env = %v", env)
	}
	for _, kv := range env {
		if _, ok := want[kv]; !ok {
			t.Errorf("unexpected %q", kv)
		}
	}
}
