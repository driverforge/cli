package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/driverforge/cli/internal/agent"
	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeapi"
	"github.com/driverforge/cli/internal/orgctx"
	"github.com/driverforge/cli/internal/ui"
)

func newDeviceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "device",
		Short: "Manage the active deploy target (controller)",
	}
	cmd.AddCommand(newDeviceListCmd(), newDeviceSelectCmd(), newDeviceNameCmd(), newDeviceShowCmd(), newDeviceCurrentCmd(), newDeviceScanCmd(), newDeviceRefreshNavigatorsCmd(), newDeviceCapabilitiesCmd())
	return cmd
}

// knownCapabilities is every agent capability this CLI build understands, in
// protocol order, with what each one unlocks — the diagnosis vocabulary for
// `device capabilities`.
var knownCapabilities = []struct{ name, what string }{
	{"deploy", "full driver deploy (stage + reinstall)"},
	{"driver-state", "installed-driver probe"},
	{agent.CapabilityDeployStream, "streaming deploy progress"},
	{agent.CapabilityBootstrap, "first-install wizard"},
	{agent.CapabilityChecksum, "upload checksum verification"},
	{agent.CapabilityNavigatorRefresh, "navigator refresh after UI changes"},
	{agent.CapabilityRemote4Relay, "relay for driverforge run"},
	{agent.CapabilityDriverInvocation, "invoke an installed driver (call, set)"},
	{agent.CapabilityDriverStateRead, "read an installed driver (state)"},
}

// newDeviceCapabilitiesCmd reports what the connected agent advertises —
// the diagnostic for "why is the CLI skipping X on this controller": every
// capability this CLI knows (advertised or missing), plus anything the agent
// advertises that this CLI build doesn't know yet.
func newDeviceCapabilitiesCmd() *cobra.Command {
	var (
		deviceFlag string
		selectFlag bool
	)
	cmd := &cobra.Command{
		Use:   "capabilities",
		Short: "Show what the agent on a controller advertises (protocol, capabilities)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			out := textOut(cmd)
			dev, err := resolveRememberedDevice(ctx, out, deviceFlag, selectFlag)
			if err != nil {
				return err
			}
			var h agent.Health
			werr := ui.WaitFor(ctx, out, ui.Interactive(flagNoTUI),
				fmt.Sprintf("Connecting to %s…", dev.Name),
				func() (string, error) {
					var herr error
					_, h, herr = dialAgent(ctx, dev)
					if herr != nil {
						return "", herr
					}
					return connectedLabel(dev, h), nil
				})
			if werr != nil {
				return agentUnreachableErr(dev, werr)
			}

			return emit(cmd, capabilitiesOf(dev, h), func(out io.Writer) error {
				printCapabilities(out, dev, h)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&deviceFlag, "device", "", "controller to inspect (name, hostname, or id)")
	cmd.Flags().BoolVar(&selectFlag, "select", false, "re-select the target controller first")
	return cmd
}

// printCapabilities lists every capability this CLI knows, advertised or
// missing, then any the agent advertises that this CLI doesn't know yet.
func printCapabilities(out io.Writer, dev orgctx.Device, h agent.Health) {
	fmt.Fprintf(out, "\n%s  ·  Anvil Agent %s  ·  protocol %d\n\n",
		controllerLabel(dev, h), firstNonEmpty(h.AgentVersion, "unknown"), h.Protocol)

	width := 0
	for _, k := range knownCapabilities {
		if len(k.name) > width {
			width = len(k.name)
		}
	}
	known := map[string]bool{}
	for _, k := range knownCapabilities {
		known[k.name] = true
		if h.Supports(k.name) {
			fmt.Fprintf(out, "  %s %-*s  %s\n", ui.StatusOK("✓"), width, k.name, ui.StatusMuted(k.what))
		} else {
			fmt.Fprintf(out, "  %s %s\n", ui.StatusMuted("–"), ui.StatusMuted(fmt.Sprintf("%-*s  %s (not advertised — upgrade the agent)", width, k.name, k.what)))
		}
	}
	// Capabilities from a future agent this CLI build predates.
	for _, c := range h.Capabilities {
		if !known[c] {
			fmt.Fprintf(out, "  %s %-*s  %s\n", ui.StatusWarn("?"), width, c, ui.StatusMuted("unknown to this CLI — upgrade driverforge"))
		}
	}
}

// capabilitiesOut is what device capabilities reports in structured output.
type capabilitiesOut struct {
	Device       deviceRefOut    `json:"device"`
	AgentVersion *string         `json:"agent_version"`
	Protocol     int             `json:"protocol"`
	Capabilities []capabilityOut `json:"capabilities"`
	// Unknown are capabilities the agent advertises that this CLI predates.
	Unknown []string `json:"unknown"`
}

type capabilityOut struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Advertised  bool   `json:"advertised"`
}

func capabilitiesOf(dev orgctx.Device, h agent.Health) capabilitiesOut {
	o := capabilitiesOut{Device: deviceRefOf(dev, h), AgentVersion: optional(h.AgentVersion), Protocol: h.Protocol,
		Capabilities: []capabilityOut{}, Unknown: []string{}}
	known := map[string]bool{}
	for _, k := range knownCapabilities {
		known[k.name] = true
		o.Capabilities = append(o.Capabilities, capabilityOut{Name: k.name, Description: k.what, Advertised: h.Supports(k.name)})
	}
	for _, c := range h.Capabilities {
		if !known[c] {
			o.Unknown = append(o.Unknown, c)
		}
	}
	return o
}

// newDeviceRefreshNavigatorsCmd triggers a Control4 navigator refresh on
// demand — navigators cache each driver's UI schema, so a UI that looks stale
// (old screens, endless spinners) needs this kick to re-read it. Deploys that
// change driver.xml trigger it automatically; this is the standalone lever.
func newDeviceRefreshNavigatorsCmd() *cobra.Command {
	var (
		deviceFlag string
		selectFlag bool
	)
	cmd := &cobra.Command{
		Use:   "refresh-navigators",
		Short: "Make navigators re-read cached driver UI (screens, tabs)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			out := textOut(cmd)
			dev, err := resolveRememberedDevice(ctx, out, deviceFlag, selectFlag)
			if err != nil {
				return err
			}
			cl, h, herr := dialAgent(ctx, dev)
			if herr != nil {
				return agentUnreachableErr(dev, herr)
			}
			if !h.Supports(agent.CapabilityNavigatorRefresh) {
				return agentMissingCapabilityErr(dev, "navigator refresh", h.AgentVersion)
			}
			rctx, cancel := context.WithTimeout(ctx, navigatorRefreshTimeout)
			defer cancel()
			if err := ui.WaitFor(ctx, out, ui.Interactive(flagNoTUI),
				fmt.Sprintf("Refreshing navigators on %s…", controllerLabel(dev, h)),
				func() (string, error) {
					if err := cl.RefreshNavigators(rctx); err != nil {
						return "", err
					}
					return "Navigators refreshed on " + controllerLabel(dev, h), nil
				}); err != nil {
				return err
			}
			return emit(cmd, refreshedOut{Device: deviceRefOf(dev, h), Refreshed: true}, noText)
		},
	}
	cmd.Flags().StringVar(&deviceFlag, "device", "", "controller to refresh (name, hostname, or id)")
	cmd.Flags().BoolVar(&selectFlag, "select", false, "re-select the target controller first")
	return cmd
}

// newDeviceCurrentCmd prints just the active device's name. A device selection
// is org-scoped, so this stays silent after an org switch until one is picked
// again — see newCurrentCmd for the shared porcelain contract.
func newDeviceCurrentCmd() *cobra.Command {
	return newCurrentCmd("Print the active device's name (for scripts and prompts)",
		func() (string, error) {
			d, err := orgctx.CurrentDevice()
			return d.Name, err
		})
}

// newDeviceListCmd lists the devices registered to the current organization.
func newDeviceListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List devices registered to the current organization",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			org, err := orgctx.Current()
			if err != nil {
				return err
			}
			devices, err := driverforgeapi.New().ListDevices(cmd.Context(), org.ID)
			if err != nil {
				return err
			}
			current, _ := orgctx.CurrentDevice()
			if structured() {
				doc := deviceListOut{Devices: []deviceOut{}}
				for _, d := range devices {
					doc.Devices = append(doc.Devices, deviceOutOf(d, current.ID))
				}
				return emit(cmd, doc, noText)
			}
			if len(devices) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "No devices registered to %s yet.\n", org.Name)
				return nil
			}
			if ui.Interactive(flagNoTUI) {
				// Live view: graph rows with a presence dot that turns green as
				// each controller is seen on the network (SSDP).
				return runDeviceListTUI(cmd.Context(), devices, current.ID)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "\tNAME\tHOST\tSTATUS")
			for _, d := range devices {
				mark := " "
				if d.ID == current.ID {
					mark = "*"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", mark, d.DisplayName(), hostOf(d), d.Status)
			}
			return tw.Flush()
		},
	}
}

// newDeviceSelectCmd selects the active device. With an argument it matches by
// deviceId, UUID, hostname, or friendly name; with no argument it shows a picker.
func newDeviceSelectCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "select [name|hostname|id]",
		Short: "Select the active deploy target",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			org, err := orgctx.Current()
			if err != nil {
				return err
			}
			devices, err := driverforgeapi.New().ListDevices(cmd.Context(), org.ID)
			if err != nil {
				return err
			}
			active := filterActive(devices)
			if len(active) == 0 {
				return noActiveDevicesErr(org.Name)
			}

			var d driverforgeapi.Device
			switch {
			case len(args) == 1:
				found := findDevice(active, args[0])
				if found == nil {
					return deviceNotFoundErr(args[0])
				}
				d = *found
			case !ui.Interactive(flagNoTUI):
				return clierr.WithCode(clierr.User("specify a device", "run `driverforge device select <name|id>`"), codeInputRequired)
			default:
				remembered, _ := orgctx.CurrentDevice()
				if d, err = pickDevice(cmd.Context(), active, remembered.ID); err != nil {
					return err
				}
			}
			if err := applyDevice(cmd.Context(), textOut(cmd), org.ID, d); err != nil {
				return err
			}
			return emit(cmd, deviceShowOut{Device: currentDeviceOut()}, noText)
		},
	}
}

// newDeviceShowCmd prints the active device.
func newDeviceShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Show the active deploy target",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d, err := orgctx.CurrentDevice()
			if err != nil {
				return err
			}
			return emit(cmd, deviceShowOut{Device: currentDeviceOut()}, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, d.Name)
				return err
			})
		},
	}
}

// --- shared helpers (used by device commands, deploy, and build --deploy) ---

// noActiveDevicesErr is the expected condition where an org has no ACTIVE
// controllers to target. It's a user-facing warning (friendly amber card, never
// reported), not a bug — register a controller and it resolves.
func noActiveDevicesErr(orgName string) error {
	return clierr.WithCode(clierr.UserT("No devices",
		fmt.Sprintf("No active devices in %s yet.", orgName),
		"register a controller by installing the Anvil Agent on it.\n\n"+urlLine("Installation guide", agentInstallURL),
	), codeNoDevices)
}

// resolveRememberedDevice returns the remembered device directly, with no
// graph round-trip, and only lists devices when none is remembered or the
// user forces a choice.
func resolveRememberedDevice(ctx context.Context, out io.Writer, pref string, forceSelect bool) (orgctx.Device, error) {
	if pref == "" && !forceSelect {
		if dev, err := orgctx.CurrentDevice(); err == nil {
			return dev, nil
		}
	}
	return resolveDeployDevice(ctx, out, pref, forceSelect)
}

// resolveDeployDevice determines the device to deploy to: an explicit pref
// (--device), else the remembered device for the current org (unless
// forceSelect), else an interactive pick. It requires a logged-in user and a
// selected org, and never auto-picks a default — deploying to the wrong
// controller is risky, so the choice is always explicit.
func resolveDeployDevice(ctx context.Context, out io.Writer, pref string, forceSelect bool) (orgctx.Device, error) {
	org, err := orgctx.Current()
	if err != nil {
		return orgctx.Device{}, err
	}
	// Listing the org's controllers is a graph round-trip (a second or two) that
	// runs on every deploy — show a transient spinner so it doesn't look stalled.
	var devices []driverforgeapi.Device
	if werr := ui.WaitFor(ctx, out, ui.Interactive(flagNoTUI), "Finding your controllers…", func() (string, error) {
		var e error
		devices, e = driverforgeapi.New().ListDevices(ctx, org.ID)
		return "Controllers discovered", e
	}); werr != nil {
		return orgctx.Device{}, werr
	}
	active := filterActive(devices)
	if len(active) == 0 {
		return orgctx.Device{}, noActiveDevicesErr(org.Name)
	}

	if pref != "" {
		d := findDevice(active, pref)
		if d == nil {
			return orgctx.Device{}, deviceNotFoundErr(pref)
		}
		return persistDevice(ctx, out, org.ID, *d)
	}

	if !forceSelect {
		if cur, err := orgctx.CurrentDevice(); err == nil && findByDeviceID(active, cur.ID) != nil {
			return cur, nil // remembered and still valid
		}
	}

	if !ui.Interactive(flagNoTUI) {
		return orgctx.Device{}, clierr.WithCode(clierr.User("no device selected", "pass --device <name|id>, or run `driverforge device select`"), codeDeviceNotSelected)
	}
	remembered, _ := orgctx.CurrentDevice()
	d, err := pickDevice(ctx, active, remembered.ID)
	if err != nil {
		return orgctx.Device{}, err
	}
	return persistDevice(ctx, out, org.ID, d)
}

// deviceResolver resolves the target device inside a run frame — a framed
// ship's device step ("Finding your controllers…") belongs in the frame, not
// as a separate spinner above it.
type deviceResolver func(ctx context.Context, f ui.Progress) (orgctx.Device, error)

// resolvedDevice wraps an already-resolved device as an instant resolver, for
// the picker path (the pick necessarily ran before the frame).
func resolvedDevice(dev orgctx.Device) deviceResolver {
	return func(context.Context, ui.Progress) (orgctx.Device, error) { return dev, nil }
}

// frameDeviceResolution decides how a framed ship resolves its target device.
// A choice that needs the interactive picker (forced re-select, or nothing
// remembered and no --device) runs before the frame — the picker is its own
// program and can't run inside one. Everything else resolves inside the frame
// as a "Finding your controllers…" step: a --device pref is looked up, a
// remembered device revalidated against the org's active list. target is the
// display name for the frame heading (best-effort before resolution).
func frameDeviceResolution(ctx context.Context, out io.Writer, pref string, forceSelect bool) (target string, resolve deviceResolver, err error) {
	// --device wins over --select, mirroring resolveDeployDevice.
	if pref != "" {
		return pref, func(ctx context.Context, f ui.Progress) (orgctx.Device, error) {
			return lookupDeviceInFrame(ctx, f, pref)
		}, nil
	}
	if !forceSelect {
		if cur, cerr := orgctx.CurrentDevice(); cerr == nil {
			return cur.Name, func(ctx context.Context, f ui.Progress) (orgctx.Device, error) {
				return validateRememberedDeviceInFrame(ctx, f, cur)
			}, nil
		}
	}
	dev, err := resolveDeployDevice(ctx, out, "", forceSelect)
	if err != nil {
		return "", nil, err
	}
	return dev.Name, resolvedDevice(dev), nil
}

// findControllersInFrame lists the org's active controllers as a frame step —
// the framed counterpart of resolveDeployDevice's discovery spinner.
func findControllersInFrame(ctx context.Context, f ui.Progress) (orgID string, active []driverforgeapi.Device, err error) {
	f.Step("Finding your controllers…")
	org, err := orgctx.Current()
	if err != nil {
		return "", nil, err
	}
	devices, err := driverforgeapi.New().ListDevices(ctx, org.ID)
	if err != nil {
		return "", nil, err
	}
	f.Logf("✓ Controllers discovered")
	active = filterActive(devices)
	if len(active) == 0 {
		return "", nil, noActiveDevicesErr(org.Name)
	}
	return org.ID, active, nil
}

// lookupDeviceInFrame resolves a --device pref against the org's controllers
// inside the frame and persists the choice (quietly — the confirmation is a
// log line, not a print above the frame).
func lookupDeviceInFrame(ctx context.Context, f ui.Progress, pref string) (orgctx.Device, error) {
	orgID, active, err := findControllersInFrame(ctx, f)
	if err != nil {
		return orgctx.Device{}, err
	}
	d := findDevice(active, pref)
	if d == nil {
		return orgctx.Device{}, deviceNotFoundErr(pref)
	}
	dev, err := persistDevice(ctx, io.Discard, orgID, *d)
	if err != nil {
		return orgctx.Device{}, err
	}
	f.Logf("✓ Using %s", dev.Name)
	return dev, nil
}

// validateRememberedDeviceInFrame confirms the remembered device is still an
// active controller in the org before deploying to it. A device that vanished
// (deleted/re-registered) is a friendly condition pointing at re-selection —
// the picker itself can't run inside the frame.
func validateRememberedDeviceInFrame(ctx context.Context, f ui.Progress, cur orgctx.Device) (orgctx.Device, error) {
	_, active, err := findControllersInFrame(ctx, f)
	if err != nil {
		return orgctx.Device{}, err
	}
	if findByDeviceID(active, cur.ID) == nil {
		return orgctx.Device{}, clierr.WithCode(clierr.User(
			fmt.Sprintf("%s is no longer registered in this org", cur.Name),
			"run `driverforge device select` to pick a controller"), codeDeviceNotFound)
	}
	return cur, nil
}

// applyDevice persists the chosen device and prints confirmation.
func applyDevice(ctx context.Context, out io.Writer, orgID string, d driverforgeapi.Device) error {
	_, err := persistDevice(ctx, out, orgID, d)
	return err
}

func persistDevice(ctx context.Context, out io.Writer, orgID string, d driverforgeapi.Device) (orgctx.Device, error) {
	od := orgctx.Device{ID: d.ID, Name: d.DisplayName(), OrgID: orgID, DeviceID: d.DeviceID, Hostname: d.Hostname, IP: d.IP}
	// Cache the agent's key pin now (best-effort); the connect path
	// refetches/refuses if it's still unavailable.
	if pin, err := driverforgeapi.New().DeviceKeyPin(ctx, d.DeviceID); err == nil {
		od.AgentKeyPin = pin
	}
	if err := orgctx.SetCurrentDevice(od); err != nil {
		return orgctx.Device{}, fmt.Errorf("saving device: %w", err)
	}
	fmt.Fprintf(out, "Using device: %s\n", od.Name)
	return od, nil
}

// filterActive keeps only ACTIVE devices (the only valid deploy targets).
func filterActive(devices []driverforgeapi.Device) []driverforgeapi.Device {
	out := make([]driverforgeapi.Device, 0, len(devices))
	for _, d := range devices {
		if strings.EqualFold(d.Status, "ACTIVE") {
			out = append(out, d)
		}
	}
	return out
}

// findDevice matches an arg against deviceId, UUID id, hostname, or friendly
// name (case-insensitive except the UUID).
func findDevice(devices []driverforgeapi.Device, arg string) *driverforgeapi.Device {
	lower := strings.ToLower(arg)
	for i := range devices {
		d := &devices[i]
		if d.ID == arg ||
			strings.EqualFold(d.DeviceID, arg) ||
			strings.ToLower(d.Hostname) == lower ||
			strings.EqualFold(d.FriendlyName, arg) {
			return d
		}
	}
	return nil
}

func findByDeviceID(devices []driverforgeapi.Device, id string) *driverforgeapi.Device {
	for i := range devices {
		if devices[i].ID == id {
			return &devices[i]
		}
	}
	return nil
}

// hostOf is the controller's connectable address. Prefer the IP: a Control4
// hostname is a controller identifier ("core1-<MAC>"), not a resolvable DNS
// name, so dialing it fails — especially across a VLAN.
func hostOf(d driverforgeapi.Device) string {
	if d.IP != "" {
		return d.IP
	}
	return d.Hostname
}

// deviceNotFoundErr is the friendly condition for a device argument that
// matches none of the organization's active controllers.
func deviceNotFoundErr(arg string) error {
	return clierr.WithCode(clierr.User(fmt.Sprintf("device %q not found", arg), "run `driverforge device list`"), codeDeviceNotFound)
}

// deviceOut is a device in structured output.
type deviceOut struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	DeviceID string `json:"hardware_id"`
	Hostname string `json:"hostname"`
	IP       string `json:"ip"`
	Status   string `json:"status,omitempty"`
	Current  bool   `json:"current"`
}

func deviceOutOf(d driverforgeapi.Device, currentID string) deviceOut {
	return deviceOut{ID: d.ID, Name: d.DisplayName(), DeviceID: d.DeviceID, Hostname: d.Hostname, IP: d.IP,
		Status: d.Status, Current: d.ID == currentID}
}

// currentDeviceOut is the selected controller, or nil when none is.
func currentDeviceOut() *deviceOut {
	d, err := orgctx.CurrentDevice()
	if err != nil {
		return nil
	}
	return &deviceOut{ID: d.ID, Name: d.Name, DeviceID: d.DeviceID, Hostname: d.Hostname, IP: d.IP, Current: true}
}

// deviceRefOut names the controller a command acted on.
type deviceRefOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func deviceRefOf(dev orgctx.Device, h agent.Health) deviceRefOut {
	return deviceRefOut{ID: dev.ID, Name: controllerLabel(dev, h)}
}

type deviceListOut struct {
	Devices []deviceOut `json:"devices"`
}

type deviceShowOut struct {
	Device *deviceOut `json:"device"`
}

type refreshedOut struct {
	Device    deviceRefOut `json:"device"`
	Refreshed bool         `json:"refreshed"`
}
