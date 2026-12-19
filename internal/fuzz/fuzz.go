// Package fuzz makes seeded fault-injection runs against a driver under
// Harness, the Driverforge test engine for Control4 drivers, with a local Lua
// 5.1 interpreter.
package fuzz

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/driverforge/cli/internal/proxyrules"
)

//go:embed fuzz.lua
var script []byte

// ErrHarnessMissing means the interpreter can't load Harness or its JSON
// library.
type ErrHarnessMissing struct{ Detail string }

func (e ErrHarnessMissing) Error() string { return "fuzz: harness not installed: " + e.Detail }

// Options describe one fuzz run.
type Options struct {
	Lua string // interpreter path
	// Dir is the project directory: Harness reads .driverforge/config.json and
	// spec/harness_ext.lua relative to it.
	Dir    string
	Driver string // entry Lua file
	XML    string // driver.xml
	// FileName is the driver's .c4z name, as C4:GetDevices reports it.
	FileName string
	Seeds    []int64
	Steps    int
	OS       string // Control4 OS to test against; "" uses the project's oldest
	Rules    []proxyrules.Rules
}

// Finding is one result from a run.
type Finding struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Step     int    `json:"step"`
	Proxy    string `json:"proxy,omitempty"`
	Name     string `json:"name,omitempty"`
	URL      string `json:"url,omitempty"`
	Callback string `json:"callback,omitempty"`
	During   string `json:"during,omitempty"`
}

// Result is one seeded run's outcome. Trace lists its steps when it
// was the only run: a replay.
type Result struct {
	Seed     int64     `json:"seed"`
	Failures []Finding `json:"failures"`
	Warnings []Finding `json:"warnings"`
	Trace    []string  `json:"trace,omitempty"`
	Stats    Stats     `json:"stats"`
}

// Stats is what one run did.
type Stats struct {
	// Started is false when the driver never got past loading.
	Started     bool     `json:"started"`
	Commands    []string `json:"commands"`    // proxy commands sent, in order
	HTTP        int      `json:"http"`        // web requests answered with a fault
	Connections int      `json:"connections"` // network and TCP connections broken
	Clock       int      `json:"clock"`       // times the clock moved
	// Programming is each driver.xml action, command, property and
	// conditional exercised, as "kind name".
	Programming []string `json:"programming"`
}

type output struct {
	SetupError string   `json:"setup_error"`
	Message    string   `json:"message"`
	Runs       []Result `json:"runs"`
}

type input struct {
	Driver    string             `json:"driver"`
	XML       string             `json:"xml"`
	FileName  string             `json:"fileName,omitempty"`
	Seeds     []int64            `json:"seeds"`
	Steps     int                `json:"steps"`
	OSVersion string             `json:"osVersion,omitempty"`
	Rules     []proxyrules.Rules `json:"rules"`
	// Trace asks for every run's steps.
	Trace bool `json:"trace,omitempty"`
}

// Run executes the runs and returns one result per seed.
func Run(ctx context.Context, o Options) ([]Result, error) {
	dir, err := os.MkdirTemp("", "driverforge-fuzz-")
	if err != nil {
		return nil, fmt.Errorf("fuzz: %w", err)
	}
	defer os.RemoveAll(dir)
	scriptPath := filepath.Join(dir, "fuzz.lua")
	inputPath := filepath.Join(dir, "input.json")
	data, err := json.Marshal(input{Driver: o.Driver, XML: o.XML, FileName: o.FileName, Seeds: o.Seeds, Steps: o.Steps, OSVersion: o.OS, Rules: o.Rules, Trace: len(o.Seeds) == 1})
	if err != nil {
		return nil, fmt.Errorf("fuzz: %w", err)
	}
	if err := os.WriteFile(scriptPath, script, 0o600); err != nil {
		return nil, fmt.Errorf("fuzz: %w", err)
	}
	if err := os.WriteFile(inputPath, data, 0o600); err != nil {
		return nil, fmt.Errorf("fuzz: %w", err)
	}
	cmd := exec.CommandContext(ctx, o.Lua, scriptPath, inputPath)
	cmd.Dir = o.Dir
	cmd.Env = withUserRocks(os.Environ())
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("fuzz: running %s: %w: %s", filepath.Base(o.Lua), err, tail(stderr.Bytes()))
	}
	var out output
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return nil, fmt.Errorf("fuzz: reading results: %w: %s", err, tail(stdout.Bytes()))
	}
	if out.SetupError == "harness_missing" {
		return nil, ErrHarnessMissing{Detail: out.Message}
	}
	if out.SetupError != "" {
		return nil, errors.New("fuzz: " + out.SetupError + ": " + out.Message)
	}
	return out.Runs, nil
}

func tail(b []byte) string {
	const limit = 2000
	b = bytes.TrimSpace(b)
	if len(b) > limit {
		b = b[len(b)-limit:]
	}
	return string(b)
}

// withUserRocks adds the user's LuaRocks tree (~/.luarocks, where
// `luarocks install --local` puts Harness) to the Lua search paths, after
// any the environment already sets, so Harness needs no `luarocks path` in
// the person's shell.
func withUserRocks(env []string) []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return env
	}
	tree := filepath.Join(home, ".luarocks")
	extra := map[string]string{
		"LUA_PATH":  filepath.Join(tree, "share", "lua", "5.1", "?.lua") + ";" + filepath.Join(tree, "share", "lua", "5.1", "?", "init.lua"),
		"LUA_CPATH": filepath.Join(tree, "lib", "lua", "5.1", "?.so"),
	}
	out := make([]string, 0, len(env)+len(extra))
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		if add, ok := extra[name]; ok {
			kv = name + "=" + value + ";" + add
			delete(extra, name)
		}
		out = append(out, kv)
	}
	for name, add := range extra {
		// ";;" keeps the interpreter's default path ahead of the user tree.
		out = append(out, name+"=;;"+add)
	}
	return out
}

// HarnessInstalled reports whether lua can load Harness, searching the same
// paths a fuzz run does.
func HarnessInstalled(ctx context.Context, lua string) bool {
	cmd := exec.CommandContext(ctx, lua, "-e", `require("driverforge.harness")`)
	cmd.Env = withUserRocks(os.Environ())
	return cmd.Run() == nil
}
