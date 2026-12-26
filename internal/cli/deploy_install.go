package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/driverforge/cli/internal/agent"
	"github.com/driverforge/cli/internal/orgctx"
	"github.com/driverforge/cli/internal/ui"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

// installAnswers answer the first-install wizard's questions from flags, so a
// driver that isn't in the project yet can be added without prompts. They are
// ignored once the driver is in the project.
type installAnswers struct {
	offered    bool   // the command takes the flags (deploy does; sync's fallback deploy doesn't)
	location   string // a location's id, its path, or a room name unique in the project
	name       string // the installed driver's name; driver.xml's <name> when empty
	properties string // a JSON object of property names to values
}

// given reports whether the flags answer the wizard. --location is the one
// question with no default.
func (a installAnswers) given() bool { return a.location != "" }

// installLocation is one place a driver can go, as structured output lists it.
type installLocation struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Type string `json:"type"`
}

// installLocations flattens the project tree to the locations a driver can be
// installed into, each with its path from the root ("Home/Main Floor/Kitchen").
func installLocations(roots []agent.ProjectNode) []installLocation {
	var out []installLocation
	var walk func(nodes []agent.ProjectNode, prefix string)
	walk = func(nodes []agent.ProjectNode, prefix string) {
		for _, n := range nodes {
			path := n.Name
			if prefix != "" {
				path = prefix + "/" + n.Name
			}
			if n.Selectable {
				out = append(out, installLocation{ID: n.ID, Path: path, Type: n.Type})
			}
			walk(n.Children, path)
		}
	}
	walk(roots, "")
	return out
}

// matchInstallLocation finds the location --location names: by id, by path,
// or by its own name when exactly one location has it. Paths and names match
// case-insensitively.
func matchInstallLocation(locations []installLocation, query string) (installLocation, error) {
	query = strings.TrimSpace(query)
	for _, l := range locations {
		if l.ID == query || strings.EqualFold(l.Path, query) {
			return l, nil
		}
	}
	var named []installLocation
	for _, l := range locations {
		if strings.EqualFold(leafName(l.Path), query) {
			named = append(named, l)
		}
	}
	switch len(named) {
	case 1:
		return named[0], nil
	case 0:
		return installLocation{}, locationRequired(fmt.Sprintf("No location in the project matches %q.", query), locations)
	default:
		return installLocation{}, locationRequired(fmt.Sprintf("More than one location is called %q.", query), named)
	}
}

func leafName(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	return path
}

// locationRequired is the failure for a missing or unmatched --location. It
// lists the locations so a coding agent can choose one and retry.
func locationRequired(message string, locations []installLocation) error {
	paths := make([]string, len(locations))
	for i, l := range locations {
		paths[i] = l.Path
	}
	return newCmdErr(codeInputRequired, message,
		"Pass --location with one of: "+strings.Join(paths, ", ")+". A name or path both work; --name and --properties are optional.").
		with("flag", "location").with("locations", locations).asUserError()
}

// installPropertyValues turns --properties, a JSON object of property names
// to values, into the values the install sets. A value may be a string,
// number or boolean. Director applies driver.xml's default to every property
// the install leaves out, so only the named ones are sent.
func installPropertyValues(props []driverxml.Property, raw string) (map[string]string, error) {
	if strings.TrimSpace(raw) == "" {
		return map[string]string{}, nil
	}
	var given map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&given); err != nil || given == nil || dec.More() {
		return nil, newCmdErr(codeUsage, "--properties isn't a JSON object.",
			`Pass the properties as a JSON object of names to values, such as --properties '{"Volume Limit": "80"}'.`).asUserError()
	}
	values := make(map[string]string, len(given))
	for key, v := range given {
		value, ok := jsonScalar(v)
		if !ok {
			return nil, newCmdErr(codeUsage, fmt.Sprintf("--properties: %q isn't a string, number or boolean.", key),
				"Give each property's value as a string, number or boolean.").asUserError()
		}
		i := slices.IndexFunc(props, func(p driverxml.Property) bool { return p.Name == key })
		if i < 0 || props[i].ReadOnly {
			return nil, newCmdErr(codeUsage, fmt.Sprintf("The driver has no settable property called %q.", key),
				"Settable properties: "+strings.Join(settableProperties(props), ", ")+".").asUserError()
		}
		normalised, err := propertyValue(props[i], value)
		if err != nil {
			return nil, newCmdErr(codeUsage, fmt.Sprintf("--properties: %s: %v.", key, err), "").asUserError()
		}
		values[key] = normalised
	}
	return values, nil
}

// jsonScalar spells a JSON string, number or boolean as a property value.
func jsonScalar(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false
}

// propertyValue checks a value against its property's type and spells
// booleans the way Control4 does.
func propertyValue(p driverxml.Property, value string) (string, error) {
	switch p.Type {
	case driverxml.TypeBool:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", "1", "yes", "on":
			return "True", nil
		case "false", "0", "no", "off":
			return "False", nil
		}
		return "", fmt.Errorf("%q isn't true or false", value)
	case driverxml.TypeList:
		if !slices.Contains(p.Items, value) {
			return "", fmt.Errorf("%q isn't one of %s", value, strings.Join(p.Items, ", "))
		}
	case driverxml.TypeInteger, driverxml.TypeRangedInteger, driverxml.TypeScroll, driverxml.TypeTrack:
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return "", fmt.Errorf("%q isn't a whole number", value)
		}
		if (p.Min != nil && n < *p.Min) || (p.Max != nil && n > *p.Max) {
			return "", fmt.Errorf("%d is outside %s", n, rangeOf(p))
		}
	case driverxml.TypeRangedFloat:
		if _, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err != nil {
			return "", fmt.Errorf("%q isn't a number", value)
		}
	}
	return value, nil
}

func rangeOf(p driverxml.Property) string {
	low, high := "", ""
	if p.Min != nil {
		low = strconv.Itoa(*p.Min)
	}
	if p.Max != nil {
		high = strconv.Itoa(*p.Max)
	}
	return low + "–" + high
}

func settableProperties(props []driverxml.Property) []string {
	var names []string
	for _, p := range props {
		if p.Name != "" && !p.ReadOnly {
			names = append(names, p.Name)
		}
	}
	if len(names) == 0 {
		return []string{"none"}
	}
	return names
}

// installFromFlags builds the install request the flags describe: it reads the
// project's locations, matches --location, and checks each of --properties against
// driver.xml before anything is sent. Without --location it fails with
// input_required, listing the locations.
func installFromFlags(ctx context.Context, cl *agent.Client, dev orgctx.Device, answers installAnswers, c4zPath, filename, hash string) (agent.InstallRequest, string, error) {
	roots, err := cl.ProjectTree(ctx)
	if err != nil {
		return agent.InstallRequest{}, "", bootstrapAgentErr(dev, err)
	}
	locations := installLocations(roots)
	if !answers.given() {
		return agent.InstallRequest{}, "", locationRequired(
			fmt.Sprintf("The driver isn't in the project on %s yet, so deploy needs to know where to add it.", dev.Name), locations)
	}
	loc, err := matchInstallLocation(locations, answers.location)
	if err != nil {
		return agent.InstallRequest{}, "", err
	}
	driverXML, err := readC4zEntry(c4zPath, "driver.xml")
	if err != nil {
		return agent.InstallRequest{}, "", err
	}
	props, err := driverxml.Properties(driverXML)
	if err != nil {
		return agent.InstallRequest{}, "", err
	}
	values, err := installPropertyValues(props, answers.properties)
	if err != nil {
		return agent.InstallRequest{}, "", err
	}
	name := strings.TrimSpace(answers.name)
	if name == "" {
		name = driverDisplayName(driverXML, filename)
	}
	return agent.InstallRequest{
		Filename:       filename,
		StructuralHash: hash,
		Location:       loc.ID,
		Name:           name,
		Properties:     values,
	}, loc.Path, nil
}

// installInFrame adds the driver to the project from flags inside the deploy's
// run frame, reporting progress the way a deploy does.
func installInFrame(ctx context.Context, f ui.Progress, cl *agent.Client, dev orgctx.Device, answers installAnswers, c4zPath, filename, hash, localVersion string) (agent.DeployEvent, error) {
	f.Step("Reading the project's locations…")
	req, path, err := installFromFlags(ctx, cl, dev, answers, c4zPath, filename, hash)
	if err != nil {
		return agent.DeployEvent{}, err
	}
	body, err := os.Open(c4zPath)
	if err != nil {
		return agent.DeployEvent{}, err
	}
	defer body.Close()
	req.C4z = body
	f.Logf("→ adding %s to %s", req.Name, path)
	return streamInFrame(f, dev, localVersion, func(onEvent func(agent.DeployEvent)) (agent.DeployEvent, error) {
		_, terminal, err := cl.Install(ctx, req, onEvent)
		return terminal, err
	})
}

// installPlain adds the driver to the project from flags with plain output.
func installPlain(ctx context.Context, out io.Writer, cl *agent.Client, dev orgctx.Device, answers installAnswers, c4zPath, filename, hash, localVersion string) (agent.DeployState, error) {
	req, path, err := installFromFlags(ctx, cl, dev, answers, c4zPath, filename, hash)
	if err != nil {
		return "", err
	}
	body, err := os.Open(c4zPath)
	if err != nil {
		return "", err
	}
	defer body.Close()
	req.C4z = body
	fmt.Fprintf(out, "\nAdding %s to %s on %s…\n", req.Name, path, dev.Name)
	_, terminal, err := cl.Install(ctx, req, ui.DeployPlain(out))
	if err != nil {
		return "", friendlyDeployErr(dev, err)
	}
	return reportPlainTerminal(out, terminal, localVersion)
}

// firstInstall decides what a deploy does when the driver isn't in the
// project yet: the flags answer the wizard, a person at a terminal gets the
// wizard, and anything else reports why it stopped.
type firstInstall struct {
	cl           *agent.Client
	health       agent.Health
	dev          orgctx.Device
	answers      installAnswers
	c4zPath      string
	filename     string
	hash         string
	localVersion string
}

// applies reports whether deployErr is a driver missing from the project on
// an agent that can add it.
func (fi firstInstall) applies(deployErr error) bool {
	return agent.Code(deployErr) == agent.CodeNotInProject && fi.health.Supports(agent.CapabilityBootstrap)
}

func (fi firstInstall) runWizard(ctx context.Context, out io.Writer) error {
	return runBootstrap(ctx, out, fi.cl, fi.dev, fi.c4zPath, fi.filename, fi.hash, fi.localVersion)
}

// inFrame handles a framed deploy's failure. It returns the install's terminal
// event, or a wizard to run after the frame (it waits on the user, so it gets
// the command's context), or the error to report.
func (fi firstInstall) inFrame(ctx context.Context, f ui.Progress, out io.Writer, deployErr error) (agent.DeployEvent, func(context.Context) error, error) {
	if !fi.applies(deployErr) || (!fi.answers.offered && structured()) {
		return agent.DeployEvent{}, nil, deployErr
	}
	if !structured() && !fi.answers.given() {
		f.Warnf("the driver isn't in the project on %s yet", fi.dev.Name)
		f.Step("First-install setup required")
		return agent.DeployEvent{}, func(ctx context.Context) error { return fi.runWizard(ctx, out) }, nil
	}
	// Under structured output a missing --location fails listing the locations.
	terminal, err := installInFrame(ctx, f, fi.cl, fi.dev, fi.answers, fi.c4zPath, fi.filename, fi.hash, fi.localVersion)
	return terminal, nil, err
}

// plain handles a plain deploy's failure. It returns the install's state, or
// an empty state when the wizard ran or the failure stands (err says which).
// The wizard gets ctx, not the deploy's deadline: it waits on the user.
func (fi firstInstall) plain(ctx, deployCtx context.Context, out io.Writer, deployErr error) (agent.DeployState, error) {
	switch {
	case !fi.applies(deployErr):
		return "", deployErr
	case ui.Interactive(flagNoTUI) && !fi.answers.given():
		return "", fi.runWizard(ctx, out)
	case fi.answers.offered:
		// Without a terminal a missing --location fails listing the locations.
		return installPlain(deployCtx, out, fi.cl, fi.dev, fi.answers, fi.c4zPath, fi.filename, fi.hash, fi.localVersion)
	default:
		return "", deployErr
	}
}
