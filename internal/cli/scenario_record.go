package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeapi"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/internal/remote4"
	"github.com/driverforge/cli/internal/scenario"
	"github.com/driverforge/cli/internal/telemetryread"
	"github.com/driverforge/cli/internal/ui"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

// maxRecordedCalls bounds a recording: each call costs a lookup.
const maxRecordedCalls = 200

// recordedHandlers are the callbacks something outside the driver makes. A
// recording leaves out the other callbacks (timers, network replies), which
// those calls set off again when the scenario runs.
var recordedHandlers = []string{"ExecuteCommand", "ReceivedFromProxy", "UIRequest", "OnPropertyChanged"}

// connectionHandler is the event a set --connection records.
const connectionHandler = "SetBindingAddress"

// recordable reports whether a captured event is a call the scenario needs to
// make again: a callback from outside the driver, a call to one of the
// driver's own functions (which only driverforge call records, since the SDK
// records no other function), or a connection pointed at a new address. The
// SDK's own restore of a kept address happens again by itself and is left out.
func recordable(e telemetryread.Entry) bool {
	if e.Name == nil {
		return false
	}
	switch name := *e.Name; {
	case slices.Contains(recordedHandlers, name):
		return true
	case name == connectionHandler:
		_, _, restored := connectionChange(e.Payload)
		return !restored
	default:
		return !remote4.KnownCallbacks()[name]
	}
}

// connectionChange reads a SetBindingAddress event: the binding, the address
// it was pointed at, and whether it was the SDK restoring a kept address.
func connectionChange(payload json.RawMessage) (binding int, address string, restored bool) {
	var p struct {
		Args struct {
			ID      int    `json:"id"`
			Address string `json:"address"`
		} `json:"args"`
		Context struct {
			Connection struct {
				Restored bool `json:"restored"`
			} `json:"connection"`
		} `json:"context"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return 0, "", false
	}
	return p.Args.ID, p.Args.Address, p.Context.Connection.Restored
}

type scenarioRecordOpts struct {
	scope        scopeFlags
	since, until string
	name, output string
}

type scenarioRecordOut struct {
	Name          string            `json:"name"`
	File          string            `json:"file,omitempty"`
	YAML          string            `json:"yaml,omitempty"`
	Steps         int               `json:"steps"`
	Calls         int               `json:"calls"`
	Skipped       int               `json:"skipped"`
	Variables     map[string]string `json:"variables"`
	Controller    string            `json:"controller"`
	DriverVersion string            `json:"driver_version"`
	DriverIDs     []int             `json:"driver_ids"`
}

func newScenarioRecordCmd() *cobra.Command {
	var o scenarioRecordOpts
	cmd := &cobra.Command{
		Use:   "record",
		Short: "Write a scenario from handler calls the driver already handled",
		Long: `Write a scenario from the calls made to a driver in a window of time: go
through a flow once in the Control4 app, or drive it with driverforge call and
set, then record it.

It records the ExecuteCommand, ReceivedFromProxy, UIRequest and
OnPropertyChanged calls, calls to the driver's own functions, and connections
pointed at a new address (named as the project's driver.xml names them, so run
it from the driver's repo). Callbacks those calls set off again by themselves,
such as timers and network replies, are left out. Values likely to change
between runs, such as IDs and session tokens, become variables.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return recordScenario(cmd, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.scope.device, "device", "", "development controller (default: the selected controller)")
	f.StringVar(&o.scope.org, "org", "", "organization name, slug, or ID")
	f.StringVar(&o.scope.project, "project", "", "project name, slug, or ID")
	f.StringVar(&o.scope.version, "version", "", "driver version to record (default: the newest in the window)")
	f.StringVar(&o.since, "since", "15m", "start of the window: a duration ago (10m) or a time")
	f.StringVar(&o.until, "until", "", "end of the window: a duration ago or a time (default: now)")
	f.StringVar(&o.name, "name", "Recorded session", "the scenario's name")
	f.StringVarP(&o.output, "output", "o", "", "file to write (default: stdout)")
	return cmd
}

func recordScenario(cmd *cobra.Command, o scenarioRecordOpts) error {
	ctx := cmd.Context()
	now := time.Now()
	since, until, err := recordWindow(o, now)
	if err != nil {
		return err
	}
	api := driverforgeapi.New()
	version := o.scope.version
	o.scope.version = ""
	scope, err := resolveScope(ctx, api, o.scope, true)
	if err != nil {
		return err
	}
	events, version, err := recordedEvents(ctx, api, scope, since, until, now, version)
	if err != nil {
		return err
	}
	conns, err := recordConnections()
	if err != nil {
		return err
	}
	calls, driverIDs, skipped, err := recordedCalls(ctx, api, scope.project.ID, conns, telemetryread.Oldest(events))
	if err != nil {
		return err
	}
	if len(calls) == 0 {
		return clierr.WithCode(clierr.User("None of the handler calls in that window can be sent again.",
			"Only calls the driver implements, from a known driver instance, can be recorded."), codeEntryNotFound)
	}
	rec, err := scenario.Record(o.name, calls)
	if err != nil {
		return err
	}
	return writeRecording(cmd, o, rec, scenarioRecordOut{
		Name: o.name, Steps: rec.Steps, Calls: len(calls), Skipped: skipped, Variables: rec.Variables,
		Controller: scope.device.mac, DriverVersion: version, DriverIDs: driverIDs,
	})
}

// recordWindow parses --since and --until; a zero until means now.
func recordWindow(o scenarioRecordOpts, now time.Time) (since, until time.Time, err error) {
	if since, err = parseWhen("since", o.since, now); err != nil || o.until == "" {
		return since, until, err
	}
	until, err = parseWhen("until", o.until, now)
	return since, until, err
}

// recordedEvents fetches the window's events and keeps the recordable ones
// from one driver version: the one asked for, or the newest in the window.
func recordedEvents(ctx context.Context, api *driverforgeapi.Client, scope *telemetryScope, since, until, now time.Time, version string) ([]telemetryread.Entry, string, error) {
	f := telemetryread.Filter{Kind: telemetryread.KindEvent, Controller: scope.device.mac, Since: since, Until: until}
	src := telemetryread.GraphSource{API: api, Filter: f, ProjectIDs: []string{scope.project.ID},
		TimeRangeMinutes: int(now.Sub(since).Minutes()) + 5, Names: scope.names}
	res, err := telemetryread.Fetch(ctx, src, telemetryread.Query{Filter: f, Tail: telemetryread.MaxPageSize})
	if err != nil {
		return nil, "", err
	}
	events := slices.DeleteFunc(res.Entries, func(e telemetryread.Entry) bool { return !recordable(e) })
	if version == "" || version == versionLatest {
		version = newestVersion(events)
	}
	events = slices.DeleteFunc(events, func(e telemetryread.Entry) bool { return deref(e.DriverVersion) != version })
	switch {
	case len(events) == 0:
		return nil, "", clierr.WithCode(clierr.User("No handler calls to record in that window.",
			"Go through the flow in the Control4 app, then record with a --since that covers it."), codeEntryNotFound)
	case len(events) > maxRecordedCalls:
		return nil, "", clierr.WithCode(clierr.User(fmt.Sprintf("The window holds %d handler calls; a recording takes at most %d.", len(events), maxRecordedCalls),
			"Narrow it with --since and --until."), codeUsage)
	}
	return events, version, nil
}

// recordConnections reads the connections the project's driver.xml declares,
// which name connection changes in the scenario. Outside the driver's repo
// there are none, and connection changes are skipped.
func recordConnections() ([]driverxml.NetworkConnection, error) {
	proj, err := project.Locate(flagProjectDir)
	if err != nil {
		return nil, nil
	}
	return projectConnections(proj)
}

// writeRecording writes the scenario to --output, into the structured result,
// or to stdout, and reports what was recorded.
func writeRecording(cmd *cobra.Command, o scenarioRecordOpts, rec scenario.Recording, doc scenarioRecordOut) error {
	switch {
	case o.output != "":
		if err := os.WriteFile(o.output, rec.YAML, 0o644); err != nil {
			return clierr.WithCode(clierr.User("The scenario can't be written.", err.Error()), codeFailed)
		}
		doc.File = o.output
	case structured():
		doc.YAML = string(rec.YAML)
	default:
		_, err := cmd.OutOrStdout().Write(rec.YAML)
		return err
	}
	return emit(cmd, doc, func(w io.Writer) error {
		ui.Fprintln(w, ui.Success(fmt.Sprintf("Recorded %d calls from version %s into %s", doc.Calls, doc.DriverVersion, o.output)))
		if doc.Skipped > 0 {
			ui.Fprintln(w, ui.Warning(fmt.Sprintf("Skipped %d calls that can't be sent again", doc.Skipped)))
		}
		if len(doc.DriverIDs) > 1 {
			ids := make([]string, len(doc.DriverIDs))
			for i, id := range doc.DriverIDs {
				ids[i] = strconv.Itoa(id)
			}
			ui.Fprintln(w, ui.Muted("Recorded from driver IDs "+strings.Join(ids, ", ")+": pass --driver-id to scenario run to choose one."))
		}
		return nil
	})
}

func newestVersion(events []telemetryread.Entry) string {
	best := ""
	for _, e := range events {
		if v := deref(e.DriverVersion); v != "" && versionLess(best, v) {
			best = v
		}
	}
	return best
}

// replayInvocation is the invocation Anvil drafts from a captured call, as
// eventReplayPreview returns it.
type replayInvocation struct {
	Kind  string  `json:"kind"`
	Name  string  `json:"name"`
	Args  []any   `json:"args"`
	Value *string `json:"value"`
}

// redactedValue is the SDK's placeholder for a value it redacted.
const redactedValue = "[redacted]"

// propertyFrom is the value a captured property change started from, nil
// when the SDK didn't record one or redacted it.
func propertyFrom(payload json.RawMessage) *string {
	var p struct {
		Context struct {
			Property struct {
				From *string `json:"from"`
			} `json:"property"`
		} `json:"context"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return nil
	}
	if from := p.Context.Property.From; from != nil && *from != redactedValue {
		return from
	}
	return nil
}

// recordedCalls turns events into calls, using Anvil's replay draft of each
// so a recording sends exactly what a replay would. Calls Anvil can't draft
// (a handler the driver doesn't implement, say) are skipped and counted. A
// connection change, which Anvil doesn't replay, becomes a set of the
// connection driver.xml declares for its binding, or is skipped without one.
func recordedCalls(ctx context.Context, api *driverforgeapi.Client, projectID string, conns []driverxml.NetworkConnection, events []telemetryread.Entry) ([]scenario.RecordedCall, []int, int, error) {
	var calls []scenario.RecordedCall
	var ids []int
	skipped := 0
	for _, e := range events {
		if e.Name != nil && *e.Name == connectionHandler {
			binding, address, _ := connectionChange(e.Payload)
			i := slices.IndexFunc(conns, func(c driverxml.NetworkConnection) bool { return c.Binding == binding })
			if i < 0 || address == "" {
				skipped++
				continue
			}
			calls = append(calls, scenario.RecordedCall{
				At: e.Time(), TraceID: e.ID, Kind: "connection", Name: conns[i].Name,
				Status: deref(e.Status), Value: &address,
			})
			continue
		}
		preview, err := api.ReplayPreview(ctx, projectID, e.ID)
		var ge *driverforgeapi.GraphError
		if errors.As(err, &ge) && !strings.EqualFold(ge.Code, "FORBIDDEN") && !strings.EqualFold(ge.Code, "UNAUTHENTICATED") {
			skipped++
			continue
		}
		if err != nil {
			return nil, nil, 0, err
		}
		var inv replayInvocation
		if json.Unmarshal(preview.Defaults, &inv) != nil || inv.Name == "" {
			skipped++
			continue
		}
		calls = append(calls, scenario.RecordedCall{
			At: e.Time(), TraceID: e.ID, Kind: inv.Kind, Name: inv.Name,
			Args: inv.Args, Status: deref(e.Status),
			Value: inv.Value, From: propertyFrom(e.Payload),
		})
		if !slices.Contains(ids, preview.DeviceID) {
			ids = append(ids, preview.DeviceID)
		}
	}
	return calls, ids, skipped, nil
}
