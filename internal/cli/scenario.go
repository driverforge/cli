package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/driverforge/cli/internal/agent"
	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeapi"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/project"
	"github.com/driverforge/cli/internal/scenario"
	"github.com/driverforge/cli/internal/telemetryread"
	"github.com/driverforge/cli/internal/ui"
	"github.com/driverforge/cli/pkg/c4z"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
	"github.com/driverforge/cli/pkg/c4z/manifest"
)

// scenarioDir is where a driver repo keeps its scenarios.
const scenarioDir = "scenarios"

func newScenarioCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "scenario",
		Short: "Run and record multi-step driver scenarios",
		Long: `Scenarios drive a driver through a multi-step flow on a development
controller, checking its replies, logs, variables and device mock at each
step. See docs/scenarios.md for the file format.`,
	}
	cmd.AddCommand(newScenarioRunCmd(), newScenarioRecordCmd())
	return cmd
}

type scenarioRunOpts struct {
	scope         scopeFlags
	configuration string
	driver        string
	driverID      int
	mocks         []string
	vars          []string
}

func newScenarioRunCmd() *cobra.Command {
	var o scenarioRunOpts
	cmd := &cobra.Command{
		Use:   "run [file...]",
		Short: "Run scenarios against the driver on a development controller",
		Long: `Run one or more scenario files, or every file in scenarios/, against the
driver on a development controller: the deployed driver, or your local code
while 'driverforge run' is running. Each call and set step really runs in the driver.

The driver is the project's, as deployed with --configuration, and its
instance is the one installed on the controller. When there's more than one,
name it with --driver-id or driverId in .driverforge/test.json. Device mocks
come from the same file, or --mock.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runScenarios(cmd, args, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.scope.device, "device", "", "development controller (default: the selected controller)")
	f.StringVar(&o.scope.org, "org", "", "organization name, slug, or ID")
	f.StringVar(&o.scope.project, "project", "", "project name, slug, or ID")
	f.StringVar(&o.scope.version, "version", "", "driver version to read telemetry for (default: the version that handles the first call)")
	f.StringVarP(&o.configuration, "configuration", "c", "", "build configuration the driver was deployed with, which names its file")
	f.StringVar(&o.driver, "driver", "", "installed driver filename including .c4z (default: the project's)")
	f.IntVar(&o.driverID, "driver-id", 0, "installed Control4 driver instance ID (default: the only one installed)")
	f.StringArrayVar(&o.mocks, "mock", nil, "device mock control URL as name=url (repeatable)")
	f.StringArrayVar(&o.vars, "var", nil, "set a scenario variable as name=value (repeatable)")
	return cmd
}

// scenarioFile is a parsed scenario and where it came from.
type scenarioFile struct {
	path string
	s    *scenario.Scenario
}

type scenarioTarget struct {
	Device        string `json:"device"`
	Controller    string `json:"controller"`
	Driver        string `json:"driver"`
	DriverID      int    `json:"driver_id"`
	DriverVersion string `json:"driver_version,omitempty"`
}

type scenarioOut struct {
	File   string         `json:"file"`
	Target scenarioTarget `json:"target"`
	scenario.Result
}

type scenarioRunOut struct {
	Passed    bool          `json:"passed"`
	Scenarios []scenarioOut `json:"scenarios"`
}

// scenarioInputs is everything a run needs before it touches the controller.
type scenarioInputs struct {
	files    []scenarioFile
	vars     map[string]string
	mocks    map[string]scenario.Mock
	filename string
	driverID int
	// connections are the network connections the project's driver.xml
	// declares, which a set step can name.
	connections []driverxml.NetworkConnection
}

// loadScenarioInputs reads and validates the scenarios, variables, test
// settings and mocks, so a mistake in any fails before anything runs.
func loadScenarioInputs(args []string, o scenarioRunOpts) (scenarioInputs, error) {
	var in scenarioInputs
	proj, projErr := project.Locate(flagProjectDir)
	if len(args) == 0 {
		if projErr != nil {
			return in, clierr.WithCode(clierr.User("No scenario files given.",
				"Pass the scenario files to run, or run from a driver repo with a scenarios/ folder."), codeUsage)
		}
		var err error
		if args, err = scenarioFiles(filepath.Join(proj.Dir, scenarioDir)); err != nil {
			return in, err
		}
	}
	var err error
	if in.vars, err = keyValues("--var", o.vars); err != nil {
		return in, err
	}
	settings := scenario.Settings{}
	if projErr == nil {
		if settings, err = scenario.LoadSettings(proj.Dir); err != nil {
			return in, clierr.WithCode(clierr.User("The test settings can't be read.", err.Error()), codeInvalidConfig)
		}
	}
	mockFlags, err := keyValues("--mock", o.mocks)
	if err != nil {
		return in, err
	}
	if in.files, err = parseScenarios(args, in.vars, func(name string) (string, error) {
		return scenarioMockHost(settings, mockFlags, name)
	}); err != nil {
		return in, err
	}
	if in.mocks, err = scenarioMocks(settings, o.mocks); err != nil {
		return in, err
	}
	in.filename, in.driverID = firstNonEmpty(o.driver, settings.Driver), o.driverID
	if in.driverID == 0 {
		in.driverID = settings.DriverID
	}
	if projErr == nil {
		if in.filename == "" {
			in.filename = projectDriverFile(proj, o.configuration)
		}
		if in.connections, err = projectConnections(proj); err != nil {
			return in, err
		}
	}
	if in.filename == "" {
		return in, clierr.WithCode(clierr.User("Scenarios need the installed driver to run against.",
			"Run from the driver's repo, or pass --driver."), codeInputRequired)
	}
	return in, nil
}

// projectConnections reads the network connections the project's driver.xml
// declares. A project without driver.xml has none.
func projectConnections(proj project.Project) ([]driverxml.NetworkConnection, error) {
	src, err := os.ReadFile(filepath.Join(proj.SrcDir, "driver.xml"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil {
		var conns []driverxml.NetworkConnection
		if conns, err = driverxml.NetworkConnections(src); err == nil {
			return conns, nil
		}
	}
	return nil, clierr.WithCode(clierr.User("The project's driver.xml can't be read.", err.Error()), codeInvalidConfig)
}

func runScenarios(cmd *cobra.Command, args []string, o scenarioRunOpts) error {
	ctx := cmd.Context()
	out := textOut(cmd)
	inputs, err := loadScenarioInputs(args, o)
	if err != nil {
		return err
	}
	files, vars, mocks, filename, driverID := inputs.files, inputs.vars, inputs.mocks, inputs.filename, inputs.driverID

	client, dev, err := dialScenarioTarget(cmd, out, o.scope.device, filename, strconv.Itoa(driverID))
	if err != nil {
		return err
	}
	if driverID == 0 {
		if driverID, err = installedInstance(ctx, client, filename); err != nil {
			return err
		}
	}
	api := driverforgeapi.New()
	in := scopeInputs(o.scope)
	scope, err := resolveProjectScope(ctx, api, in)
	if err != nil {
		return err
	}
	if in.version != "" && in.version != versionLatest {
		if err := scope.resolveVersion(ctx, api, in.version); err != nil {
			return err
		}
	}
	controller := strings.ToUpper(dev.DeviceID)
	tel := &graphTelemetry{api: api, projectID: scope.project.ID, controller: controller}

	doc := scenarioRunOut{Passed: true}
	for _, f := range files {
		ui.Fprintln(out, "\n"+ui.Heading(f.s.Name)+ui.Muted("  "+f.path))
		r := &scenario.Runner{
			Driver:      &agentDriver{client: client, filename: filename, driverID: strconv.Itoa(driverID)},
			Telemetry:   tel,
			Mocks:       mocks,
			Vars:        vars,
			Version:     scope.version,
			Connections: inputs.connections,
			OnStep:      func(sr scenario.StepResult) { writeStep(out, sr) },
		}
		res, err := r.Run(ctx, f.s)
		so := scenarioOut{File: f.path, Result: res, Target: scenarioTarget{
			Device: dev.Name, Controller: controller, Driver: filename, DriverID: driverID, DriverVersion: res.DriverVersion,
		}}
		doc.Scenarios = append(doc.Scenarios, so)
		doc.Passed = doc.Passed && res.Passed
		if errors.Is(err, context.Canceled) {
			_ = emit(cmd, doc, noText)
			return silentExit(exitInterrupted)
		}
	}
	if err := emit(cmd, doc, func(w io.Writer) error { return writeScenarioSummary(w, doc) }); err != nil {
		return err
	}
	if !doc.Passed {
		failed := 0
		for _, s := range doc.Scenarios {
			if !s.Passed {
				failed++
			}
		}
		e := newCmdErr(codeScenarioFailed, fmt.Sprintf("%d of %d scenarios failed.", failed, len(doc.Scenarios)),
			"Read each failed step's checks, and its trace_id with driverforge get.")
		if structured() {
			writeJSON(cmd.ErrOrStderr(), map[string]any{"error": e})
		}
		return silentExit(1)
	}
	return nil
}

// scenarioFiles lists the YAML files in dir, sorted.
func scenarioFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if !e.IsDir() && (ext == ".yaml" || ext == ".yml") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	if len(files) == 0 {
		return nil, clierr.WithCode(clierr.User("No scenarios to run.",
			"Add scenario files to scenarios/, or record one with driverforge scenario record."), codeUsage)
	}
	sort.Strings(files)
	return files, nil
}

// parseScenarios reads and validates every file before any runs, so a typo
// in the last doesn't surface an hour into an overnight run.
// parseScenarios reads and checks the scenario files. Each ${mock.<name>.host}
// a file uses is added to vars from mockHost, unless --var already set it.
func parseScenarios(paths []string, vars map[string]string, mockHost func(name string) (string, error)) ([]scenarioFile, error) {
	var files []scenarioFile
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, clierr.WithCode(clierr.User("A scenario file can't be read.", err.Error()), codeScenarioInvalid)
		}
		s, err := scenario.Parse(p, data)
		if err == nil {
			err = addMockHosts(s, vars, mockHost)
		}
		if err == nil {
			err = s.Check(p, vars)
		}
		if clierr.IsUser(err) {
			return nil, err
		}
		if err != nil {
			return nil, clierr.WithCode(clierr.UserT("Invalid scenario", err.Error(),
				"See docs/scenarios.md for the file format."), codeScenarioInvalid)
		}
		files = append(files, scenarioFile{path: p, s: s})
	}
	return files, nil
}

// keyValues parses repeated name=value flags.
func keyValues(flag string, values []string) (map[string]string, error) {
	out := map[string]string{}
	for _, kv := range values {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, clierr.WithCode(clierr.User(fmt.Sprintf("%s %q isn't name=value.", flag, kv),
				fmt.Sprintf("Pass %s name=value.", flag)), codeUsage)
		}
		out[strings.TrimSpace(k)] = v
	}
	return out, nil
}

func scenarioMocks(settings scenario.Settings, flags []string) (map[string]scenario.Mock, error) {
	urls := map[string]string{}
	for name, m := range settings.Mocks {
		urls[name] = m.ControlURL()
	}
	override, err := keyValues("--mock", flags)
	if err != nil {
		return nil, err
	}
	for name, u := range override {
		urls[name] = u
	}
	mocks := map[string]scenario.Mock{}
	for name, u := range urls {
		m, err := scenario.NewHTTPMock(u)
		if err != nil {
			return nil, clierr.WithCode(clierr.User(fmt.Sprintf("Mock %s has an invalid control URL.", name), err.Error()), codeUsage)
		}
		mocks[name] = m
	}
	return mocks, nil
}

// dialScenarioTarget connects to the controller's agent, checking it can
// call the driver.
func dialScenarioTarget(cmd *cobra.Command, out io.Writer, device, filename, driverID string) (*agent.Client, deviceRef, error) {
	ctx := cmd.Context()
	dev, err := resolveRememberedDevice(ctx, out, device, false)
	if err != nil {
		return nil, deviceRef{}, err
	}
	client, health, err := dialAgent(ctx, dev)
	if err != nil {
		return nil, deviceRef{}, agentUnreachableErr(dev, err)
	}
	for _, capability := range []string{agent.CapabilityDriverInvocation, agent.CapabilityDriverStateRead} {
		if !health.Supports(capability) {
			return nil, deviceRef{}, agentMissingCapabilityErr(dev, capability, health.AgentVersion)
		}
	}
	ref := deviceRef{Name: dev.Name, DeviceID: dev.DeviceID}
	if ref.DeviceID == "" {
		ref.DeviceID = health.ControllerMac
	}
	return client, ref, nil
}

type deviceRef struct{ Name, DeviceID string }

// agentDriver calls the driver through the controller's Anvil agent.
type agentDriver struct {
	client             *agent.Client
	filename, driverID string
}

func (d *agentDriver) Invoke(ctx context.Context, call agent.DriverInvocation) (string, error) {
	trace, err := d.client.Invoke(ctx, d.filename, d.driverID, call)
	if err != nil {
		return "", invocationError(err, "The callback request could not be submitted.")
	}
	return trace, nil
}

func (d *agentDriver) Snapshot(ctx context.Context) (agent.DriverSnapshot, error) {
	s, err := d.client.ReadDriverSnapshot(ctx, d.filename, d.driverID)
	if err != nil {
		return s, invocationError(err, "The driver state could not be read.")
	}
	return s, nil
}

// graphTelemetry reads the driver's telemetry for one controller.
type graphTelemetry struct {
	api        *driverforgeapi.Client
	projectID  string
	controller string
}

func (g *graphTelemetry) Callback(ctx context.Context, traceID string) (*telemetryread.Entry, error) {
	e, err := g.api.Event(ctx, []string{g.projectID}, traceID)
	if err != nil || e == nil {
		return nil, err
	}
	entry := telemetryread.FromEvent(*e, nil)
	return &entry, nil
}

func (g *graphTelemetry) Logs(ctx context.Context, q scenario.Query) ([]telemetryread.Entry, error) {
	return g.read(ctx, telemetryread.KindLog, q)
}

func (g *graphTelemetry) Errors(ctx context.Context, q scenario.Query) ([]telemetryread.Entry, error) {
	return g.read(ctx, telemetryread.KindError, q)
}

func (g *graphTelemetry) Events(ctx context.Context, q scenario.Query) ([]telemetryread.Entry, error) {
	return g.read(ctx, telemetryread.KindEvent, q)
}

func (g *graphTelemetry) read(ctx context.Context, kind telemetryread.Kind, q scenario.Query) ([]telemetryread.Entry, error) {
	f := telemetryread.Filter{
		Kind: kind, Controller: g.controller, DriverVersion: q.Version,
		CorrelationID: q.TraceID, Since: q.Since,
	}
	window := 60
	if !q.Since.IsZero() {
		// The window is counted back from now; reach a little past Since
		// for clock differences between here and the controller.
		window = int(time.Since(q.Since).Minutes()) + 5
	}
	src := telemetryread.GraphSource{API: g.api, Filter: f, ProjectIDs: []string{g.projectID}, TimeRangeMinutes: window}
	res, err := telemetryread.Fetch(ctx, src, telemetryread.Query{Filter: f, Tail: telemetryread.MaxPageSize})
	return res.Entries, err
}

// writeStep prints one finished step.
func writeStep(w io.Writer, sr scenario.StepResult) {
	label := fmt.Sprintf("%d. %s", sr.Index, sr.Name)
	took := ui.Muted(fmt.Sprintf("  %.1fs", float64(sr.ElapsedMS)/1000))
	switch sr.Status {
	case scenario.StatusPassed:
		ui.Fprintln(w, ui.Success(label)+took)
	case scenario.StatusSkipped:
		ui.Fprintln(w, ui.Muted("– "+label+" (skipped)"))
	case scenario.StatusError:
		ui.Fprintln(w, ui.Failure("✗ "+label+": "+sr.Error)+took)
	default:
		ui.Fprintln(w, ui.Failure("✗ "+label)+took)
		for _, c := range sr.Checks {
			if !c.Passed {
				ui.Fprintln(w, ui.Failure("    "+c.Check+": "+c.Message))
			}
		}
		if sr.TraceID != "" {
			ui.Fprintln(w, ui.Muted("    driverforge get "+sr.TraceID))
		}
	}
}

func writeScenarioSummary(w io.Writer, doc scenarioRunOut) error {
	passed := 0
	for _, s := range doc.Scenarios {
		if s.Passed {
			passed++
		}
	}
	line := fmt.Sprintf("%d of %d scenarios passed", passed, len(doc.Scenarios))
	if doc.Passed {
		ui.Fprintln(w, "\n"+ui.Success(line))
	} else {
		ui.Fprintln(w, "\n"+ui.Failure("✗ "+line))
	}
	return nil
}

// projectDriverFile is the file a deploy of the project installs, or "" when
// the manifest can't be read.
func projectDriverFile(proj project.Project, configuration string) string {
	man, err := manifest.Parse(proj.ManifestPath)
	if err != nil {
		return ""
	}
	cfg, _ := driverforgeconfig.Load(proj.Dir)
	_, noSuffix := configurationDefaults(cfg, configuration)
	return c4z.ArtifactName(man.Name, configuration, noSuffix) + ".c4z"
}

// installedInstance is the one instance of filename on the controller.
func installedInstance(ctx context.Context, client *agent.Client, filename string) (int, error) {
	state, err := client.DriverState(ctx, filename)
	if err != nil {
		return 0, invocationError(err, "The installed driver couldn't be looked up.")
	}
	switch {
	case !state.Installed:
		return 0, clierr.WithCode(clierr.User(filename+" isn't installed on the controller.",
			"Deploy it with driverforge deploy, or pass --driver, and --configuration if it was deployed with one."), agent.CodeNotInstalled)
	case len(state.DeviceIDs) == 1:
		return state.DeviceIDs[0], nil
	case len(state.DeviceIDs) > 1:
		ids := make([]string, len(state.DeviceIDs))
		for i, id := range state.DeviceIDs {
			ids[i] = strconv.Itoa(id)
		}
		return 0, newCmdErr(codeInputRequired,
			fmt.Sprintf("%s has %d instances on the controller.", filename, len(ids)),
			"Pass --driver-id, or set driverId in "+scenario.SettingsFile+", to one of: "+strings.Join(ids, ", ")+".").
			with("flag", "driver-id").with("driver_ids", state.DeviceIDs).asUserError()
	}
	return 0, newCmdErr(codeInputRequired, "The driver's instance on the controller can't be looked up.",
		"Pass --driver-id, or set driverId in "+scenario.SettingsFile+". Upgrading the Anvil Agent lets the CLI find it.").
		with("flag", "driver-id").asUserError()
}

// addMockHosts sets each ${mock.<name>.host} the scenario uses.
func addMockHosts(s *scenario.Scenario, vars map[string]string, mockHost func(name string) (string, error)) error {
	for _, name := range s.MockHosts() {
		key := "mock." + name + ".host"
		if _, ok := vars[key]; ok {
			continue
		}
		host, err := mockHost(name)
		if err != nil {
			return err
		}
		vars[key] = host
	}
	return nil
}

// scenarioMockHost is the address the controller reaches a mock at, from
// --mock or the test settings.
func scenarioMockHost(settings scenario.Settings, flags map[string]string, name string) (string, error) {
	m, ok := settings.Mocks[name]
	if u, flagged := flags[name]; flagged {
		m, ok = scenario.MockSettings{URL: u}, true
	}
	if !ok {
		return "", clierr.WithCode(clierr.UserT("Invalid scenario",
			fmt.Sprintf("A scenario uses ${mock.%s.host}, but there's no mock named %s.", name, name),
			fmt.Sprintf(`Add it to mocks in %s, such as "%s": {"port": 8080}, or pass --mock %s=<url>.`, scenario.SettingsFile, name, name)), codeScenarioInvalid)
	}
	return mockHost(m)
}
