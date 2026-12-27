package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/driverforge/cli/internal/agent"
	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
	"github.com/spf13/cobra"
)

// invocationTarget is the installed driver call, set and state reach. An
// empty filename is the project's driver file, as a deploy with the same
// configuration installs it; an empty driverID is that file's one instance.
type invocationTarget struct {
	device, filename, driverID, configuration string
}

type invocationRunner func(*cobra.Command, invocationTarget, agent.DriverInvocation) error

func newCallCmd(run invocationRunner) *cobra.Command {
	var target invocationTarget
	cmd := &cobra.Command{
		Use:   "call <function> [arguments]",
		Short: "Call a function on a development driver",
		Long: `Call a function on a development driver: a Control4 callback such as
ExecuteCommand, ReceivedFromProxy or UIRequest, or any global function the
driver defines. Arguments are a JSON array, passed in order:

  driverforge call ExecuteCommand '["START",{"ID":"7"}]'
  driverforge call ReceivedFromProxy '[5001,"ON",{}]' --driver example.c4z --driver-id 42

Without --driver it calls the project's driver, and without --driver-id its
one installed instance. The call runs through the driver's SDK, which records it as an event with its
result; read it with driverforge events --correlation-id <traceId>.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			call := agent.DriverInvocation{Kind: agent.InvocationCall, Name: args[0]}
			if !agent.IsFunctionName(call.Name) {
				return clierr.WithCode(clierr.User(fmt.Sprintf("%q isn't a function a call can run.", call.Name),
					"Name a function the driver defines or a Control4 callback, such as ExecuteCommand. Lua's built-in functions, such as print, can't be called."), "bad_request")
			}
			if len(args) == 2 {
				var err error
				if call.Args, err = callArguments(args[1]); err != nil {
					return err
				}
			}
			return run(cmd, target, call)
		},
	}
	addInvocationTargetFlags(cmd, &target)
	return cmd
}

// callArguments parses a call's arguments: a JSON array without nulls, since
// a call can't pass nil.
func callArguments(raw string) ([]any, error) {
	var args []any
	if err := json.Unmarshal([]byte(raw), &args); err != nil || args == nil || slices.Contains(args, nil) {
		return nil, clierr.WithCode(clierr.User("Invalid call arguments.",
			`Pass the arguments as a JSON array without nulls, such as '["START",{"ID":"7"}]'.`), "bad_request")
	}
	return args, nil
}

func newSetCmd(run invocationRunner) *cobra.Command {
	var target invocationTarget
	var property, connection string
	cmd := &cobra.Command{
		Use:   "set (--property <name> | --connection <name>) <value>",
		Short: "Change a property or a connection's address on a development driver",
		Long: `Change a property or a network connection's address on a development driver,
as a dealer would in Composer's Properties or Connections tab.

  driverforge set --property "Volume Limit" 80
  driverforge set --connection "Device Control" 192.168.1.20 --driver example.c4z --driver-id 42

A property change calls the driver's OnPropertyChanged. A connection is one
driver.xml declares as a network connection, named by its connectionname or
binding id: the driver points it at the address and reconnects it. The address
holds across a redeploy and a controller restart, until it's changed in
Composer or set back to the address saved there.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if (property == "") == (connection == "") || len(args) != 1 {
				return newCmdErr(codeUsage, "Give either --property or --connection, then the new value.",
					`Change a property with --property "<name>" <value>, or a connection's address with --connection "<name>" <address>.`).asUserError()
			}
			call, err := setInvocation(property, connection, args[0])
			if err != nil {
				return err
			}
			return run(cmd, target, call)
		},
	}
	cmd.Flags().StringVar(&property, "property", "", "the property to change")
	cmd.Flags().StringVar(&connection, "connection", "", "the network connection to point at an address (its name or binding id)")
	addInvocationTargetFlags(cmd, &target)
	return cmd
}

// setInvocation is what set sends: a property change when property is given,
// otherwise a change to the connection named, resolved against the project's
// driver.xml.
func setInvocation(property, connection, value string) (agent.DriverInvocation, error) {
	if property != "" {
		return agent.DriverInvocation{Kind: agent.InvocationProperty, Name: property, Value: value}, nil
	}
	if strings.TrimSpace(value) == "" {
		return agent.DriverInvocation{}, newCmdErr(codeUsage, "A connection needs an address.",
			`Pass the address after the connection, such as --connection "Device Control" 192.168.1.20.`).asUserError()
	}
	proj, err := requireProject(flagProjectDir)
	if err != nil {
		return agent.DriverInvocation{}, err
	}
	conns, err := projectConnections(proj)
	if err != nil {
		return agent.DriverInvocation{}, err
	}
	conn, ok := driverxml.FindNetworkConnection(conns, connection)
	switch {
	case ok:
		return agent.ConnectionChange(conn, value), nil
	case len(conns) == 0:
		return agent.DriverInvocation{}, newCmdErr(codeUsage, "driver.xml declares no network connection.",
			"A connection is a <connection> with <type>4</type>. For an address the driver reads from a property, use --property.").asUserError()
	default:
		return agent.DriverInvocation{}, newCmdErr(codeUsage, fmt.Sprintf("driver.xml has no network connection %q.", connection),
			"Network connections: "+strings.Join(driverxml.NetworkConnectionNames(conns), ", ")+".").
			with("connections", driverxml.NetworkConnectionNames(conns)).asUserError()
	}
}

func addInvocationTargetFlags(cmd *cobra.Command, t *invocationTarget) {
	cmd.Flags().StringVar(&t.device, "device", "", "development controller (default: currently selected controller)")
	cmd.Flags().StringVar(&t.filename, "driver", "", "installed driver filename including .c4z (default: the project's driver)")
	cmd.Flags().StringVar(&t.driverID, "driver-id", "", "installed Control4 driver instance ID (default: the driver's one instance)")
	cmd.Flags().StringVarP(&t.configuration, "configuration", "c", "", "build configuration the driver was deployed with, which names its file")
}

func newStateCmd() *cobra.Command {
	var target invocationTarget
	cmd := &cobra.Command{
		Use:   "state",
		Short: "Read a development driver's variables and properties as JSON",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, target, err := dialInvocationTarget(cmd, cmd.ErrOrStderr(), target, agent.CapabilityDriverStateRead)
			if err != nil {
				return err
			}
			snapshot, err := client.ReadDriverSnapshot(cmd.Context(), target.filename, target.driverID)
			if err != nil {
				return invocationError(err, "The driver state could not be read.")
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(snapshot)
		},
	}
	addInvocationTargetFlags(cmd, &target)
	return cmd
}

// resolveInvocationFile checks the instance ID and fills in the driver file
// from the project when --driver wasn't given.
func resolveInvocationFile(t invocationTarget) (invocationTarget, error) {
	if t.driverID != "" {
		if id, err := strconv.ParseUint(t.driverID, 10, 32); err != nil || id == 0 {
			return t, clierr.WithCode(clierr.User(fmt.Sprintf("%q isn't a driver instance ID.", t.driverID),
				"Pass --driver-id as the installed driver's Control4 instance ID, such as 42."), "bad_request")
		}
	}
	if strings.TrimSpace(t.filename) != "" {
		return t, nil
	}
	if proj, err := project.Locate(flagProjectDir); err == nil {
		t.filename = projectDriverFile(proj, t.configuration)
	}
	if t.filename == "" {
		return t, newCmdErr(codeInputRequired, "There's no driver project here to take the driver from.",
			"Run this in the driver's project, or pass --driver with the installed driver's filename.").
			with("flag", "driver").asUserError()
	}
	return t, nil
}

func dialInvocationTarget(cmd *cobra.Command, out io.Writer, t invocationTarget, capability string) (*agent.Client, invocationTarget, error) {
	t, err := resolveInvocationFile(t)
	if err != nil {
		return nil, t, err
	}
	ctx := cmd.Context()
	dev, err := resolveRememberedDevice(ctx, out, t.device, false)
	if err != nil {
		return nil, t, err
	}
	client, health, err := dialAgent(ctx, dev)
	if err != nil {
		return nil, t, agentUnreachableErr(dev, err)
	}
	if !health.Supports(capability) {
		return nil, t, agentMissingCapabilityErr(dev, capability, health.AgentVersion)
	}
	if t.driverID == "" {
		id, err := installedInstance(ctx, client, t.filename)
		if err != nil {
			return nil, t, err
		}
		t.driverID = strconv.Itoa(id)
	}
	return client, t, nil
}

func runInvocation(cmd *cobra.Command, target invocationTarget, call agent.DriverInvocation) error {
	client, target, err := dialInvocationTarget(cmd, textOut(cmd), target, agent.CapabilityDriverInvocation)
	if err != nil {
		return err
	}
	traceID, err := client.Invoke(cmd.Context(), target.filename, target.driverID, call)
	if err != nil {
		return invocationError(err, "The request could not be submitted.")
	}
	return emit(cmd, map[string]string{"status": "accepted", "traceId": traceID}, func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "Accepted for delivery. Trace ID: %s\n", traceID)
		return err
	})
}

func invocationError(err error, message string) error {
	code, hint := agent.Code(err), "Check the controller and installed driver."
	switch code {
	case "":
		return err
	case "not_installed":
		hint = "Check that --driver and --driver-id identify the same installed driver."
	case "driver_state_timeout":
		hint = "Check that the running driver uses an SDK version that supports state reads."
	}
	return clierr.WithCode(clierr.User(message, hint), code)
}
