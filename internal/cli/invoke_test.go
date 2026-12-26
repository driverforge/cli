package cli

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/driverforge/cli/internal/agent"
	"github.com/spf13/cobra"
)

func TestInvocationCommands(t *testing.T) {
	for _, tt := range []struct {
		name       string
		newCommand func(invocationRunner) *cobra.Command
		args       []string
		want       agent.DriverInvocation
	}{
		{"call without arguments", newCallCmd, []string{"RefreshStations"}, agent.DriverInvocation{Kind: agent.InvocationCall, Name: "RefreshStations"}},
		{"call a command", newCallCmd, []string{"ExecuteCommand", `["START",{"MODE":"eco"}]`}, agent.DriverInvocation{Kind: agent.InvocationCall, Name: "ExecuteCommand", Args: []any{"START", map[string]any{"MODE": "eco"}}}},
		{"call a proxy message", newCallCmd, []string{"ReceivedFromProxy", `[5001,"ON",{}]`}, agent.DriverInvocation{Kind: agent.InvocationCall, Name: "ReceivedFromProxy", Args: []any{float64(5001), "ON", map[string]any{}}}},
		{"clear property", newSetCmd, []string{"--property", "Label", ""}, agent.DriverInvocation{Kind: agent.InvocationProperty, Name: "Label"}},
		{"property named like a heading", newSetCmd, []string{"--property", "====OPTIONS====", "a=b"}, agent.DriverInvocation{Kind: agent.InvocationProperty, Name: "====OPTIONS====", Value: "a=b"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			cmd := tt.newCommand(func(_ *cobra.Command, target invocationTarget, got agent.DriverInvocation) error {
				called = true
				want := invocationTarget{device: "dev", filename: "example.c4z", driverID: "42", configuration: "mock"}
				if target != want || !reflect.DeepEqual(tt.want, got) {
					t.Errorf("unexpected invocation %+v %+v", target, got)
				}
				return nil
			})
			cmd.SetArgs(append([]string{"--device", "dev", "--driver", "example.c4z", "--driver-id", "42", "-c", "mock"}, tt.args...))
			if err := cmd.Execute(); err != nil || !called {
				t.Fatalf("Execute: called=%v, err=%v", called, err)
			}
		})
	}
}

func TestCallRejectsInvalidArgumentsBeforeDispatch(t *testing.T) {
	for _, args := range [][]string{
		{"ExecuteCommand", `{"MODE":"eco"}`},
		{"ExecuteCommand", `["START",null]`},
		{"ExecuteCommand", `not json`},
		{"ExecuteCommand", `null`},
		{"os.exit"},
		{"print", `["x"]`},
		{"Driver:Run", `[]`},
	} {
		cmd := newCallCmd(func(*cobra.Command, invocationTarget, agent.DriverInvocation) error {
			t.Fatal("invalid input dispatched")
			return nil
		})
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs(append([]string{"--driver", "example.c4z", "--driver-id", "42"}, args...))
		if err := cmd.Execute(); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

// connectionProject writes a project whose driver.xml declares a network
// connection and a proxy connection, and makes it the current project.
func connectionProject(t *testing.T, connections string) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"manifest.c4zproj": `<Driver type="c4z" name="acme-tv"><Items><Item type="file" name="driver.xml"/></Items></Driver>`,
		"driver.xml":       "<devicedata>\n  <name>Acme TV</name>\n  <connections>" + connections + "</connections>\n</devicedata>\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := flagProjectDir
	flagProjectDir = dir
	t.Cleanup(func() { flagProjectDir = old })
}

const tvConnections = `<connection><id>6001</id><connectionname>Device Control</connectionname><type>4</type>
  <classes><class><classname>TCP</classname><ports><port><number>23</number><auto_connect>True</auto_connect></port></ports></class></classes>
</connection>
<connection><id>5001</id><connectionname>TV</connectionname><type>2</type></connection>`

func TestSetConnection(t *testing.T) {
	connectionProject(t, tvConnections)
	want := agent.DriverInvocation{Kind: agent.InvocationConnection, Name: "Device Control", Binding: 6001, Address: "192.168.1.20",
		Ports: []agent.ConnectionPort{{Number: 23, Type: "TCP", Connect: true}}}
	for _, name := range []string{"Device Control", "device control", "6001"} {
		var got agent.DriverInvocation
		cmd := newSetCmd(func(_ *cobra.Command, _ invocationTarget, call agent.DriverInvocation) error { got = call; return nil })
		cmd.SetArgs([]string{"--driver", "example.c4z", "--driver-id", "42", "--connection", name, "192.168.1.20"})
		if err := cmd.Execute(); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("--connection %q: %+v, %v", name, got, err)
		}
	}
}

func TestSetRejectsBeforeDispatch(t *testing.T) {
	connectionProject(t, tvConnections)
	for _, args := range [][]string{
		{"Label", "x"},
		{"--property", "Label", "--connection", "Device Control", "x"},
		{"--connection", "TV", "192.168.1.20"},
		{"--connection", "Device Control", " "},
		{"--property", "Label"},
	} {
		cmd := newSetCmd(func(*cobra.Command, invocationTarget, agent.DriverInvocation) error {
			t.Fatal("invalid input dispatched")
			return nil
		})
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs(append([]string{"--driver", "example.c4z", "--driver-id", "42"}, args...))
		if err := cmd.Execute(); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestSetConnectionNamesTheConnections(t *testing.T) {
	connectionProject(t, tvConnections)
	_, err := setInvocation("", "Discovery", "192.168.1.20")
	var ce *cmdErr
	if !errors.As(err, &ce) || ce.Code != codeUsage || !reflect.DeepEqual(ce.Details["connections"], []string{"Device Control (6001)"}) {
		t.Fatalf("err = %#v", err)
	}
	connectionProject(t, "")
	if _, err := setInvocation("", "Device Control", "192.168.1.20"); !errors.As(err, &ce) || ce.Code != codeUsage {
		t.Errorf("no connections: err = %v", err)
	}
}

// Without --driver, call, set and state take the project's driver file, named
// for the configuration it was deployed with; outside a project they ask for it.
func TestInvocationTargetDefaultsToTheProjectDriver(t *testing.T) {
	connectionProject(t, tvConnections)
	for _, tc := range []struct {
		in   invocationTarget
		want string
	}{
		{invocationTarget{}, "acme-tv.c4z"},
		{invocationTarget{configuration: "mock"}, "acme-tv-mock.c4z"},
		{invocationTarget{filename: "other.c4z", driverID: "7"}, "other.c4z"},
	} {
		got, err := resolveInvocationFile(tc.in)
		if err != nil || got.filename != tc.want {
			t.Errorf("%+v: %q, %v", tc.in, got.filename, err)
		}
	}
	if _, err := resolveInvocationFile(invocationTarget{filename: "x.c4z", driverID: "0"}); err == nil {
		t.Error("accepted instance ID 0")
	}

	flagProjectDir = t.TempDir()
	var ce *cmdErr
	if _, err := resolveInvocationFile(invocationTarget{}); !errors.As(err, &ce) || ce.Code != codeInputRequired {
		t.Errorf("outside a project: %v", err)
	}
}
