// Package fuzz runs seeded fault-injection sessions against a driver under
// Harness, the Control4 test harness, with a local Lua 5.1 interpreter.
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
	Seeds  []int64
	Steps  int
	OS     string // Control4 OS to emulate; "" uses the project's oldest
	Rules  []proxyrules.Rules
}

// Finding is one result from a session.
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

// Session is one seeded session's outcome. Trace lists its steps when it
// failed.
type Session struct {
	Seed     int64     `json:"seed"`
	Failures []Finding `json:"failures"`
	Warnings []Finding `json:"warnings"`
	Trace    []string  `json:"trace,omitempty"`
}

type output struct {
	SetupError string    `json:"setup_error"`
	Message    string    `json:"message"`
	Sessions   []Session `json:"sessions"`
}

type input struct {
	Driver    string             `json:"driver"`
	XML       string             `json:"xml"`
	Seeds     []int64            `json:"seeds"`
	Steps     int                `json:"steps"`
	OSVersion string             `json:"osVersion,omitempty"`
	Rules     []proxyrules.Rules `json:"rules"`
}

// Run executes the sessions and returns one result per seed.
func Run(ctx context.Context, o Options) ([]Session, error) {
	dir, err := os.MkdirTemp("", "driverforge-fuzz-")
	if err != nil {
		return nil, fmt.Errorf("fuzz: %w", err)
	}
	defer os.RemoveAll(dir)
	scriptPath := filepath.Join(dir, "fuzz.lua")
	inputPath := filepath.Join(dir, "input.json")
	data, err := json.Marshal(input{Driver: o.Driver, XML: o.XML, Seeds: o.Seeds, Steps: o.Steps, OSVersion: o.OS, Rules: o.Rules})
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
	return out.Sessions, nil
}

func tail(b []byte) string {
	const limit = 2000
	b = bytes.TrimSpace(b)
	if len(b) > limit {
		b = b[len(b)-limit:]
	}
	return string(b)
}
