package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/driverforge/cli/internal/agent"
	"github.com/driverforge/cli/internal/orgctx"
	"github.com/driverforge/cli/internal/ui"
)

// deployStreamInFrame streams the deploy reporting progress into the frame.
// The spinner line always carries a present-tense "what's happening now" label
// derived from the deploy state — the agent's Step strings describe the state
// just reached ("driver written to controller") and belong in the log, not on
// a spinner. The terminal event maps to the same outcomes the plain path uses
// — a failure error, an amber warning for confirmed-with-errors / unconfirmed,
// or the deployed-version success label. It returns the terminal event, its
// Version resolved to the version now running.
func deployStreamInFrame(ctx context.Context, f ui.Progress, cl *agent.Client, dev orgctx.Device, filename, hash string, body io.Reader, optIn bool, oldAgentVersion, localVersion string) (agent.DeployEvent, error) {
	f.Step("Uploading the driver…")
	return streamInFrame(f, dev, localVersion, func(onEvent func(agent.DeployEvent)) (agent.DeployEvent, error) {
		return streamDeploy(ctx, cl, dev, filename, hash, "", body, optIn, oldAgentVersion, onEvent)
	})
}

// streamInFrame runs a deploy-shaped stream (a deploy, or an install, which is
// a deploy that also creates the device) and reports its progress and outcome
// in the run frame.
func streamInFrame(f ui.Progress, dev orgctx.Device, localVersion string, stream func(onEvent func(agent.DeployEvent)) (agent.DeployEvent, error)) (agent.DeployEvent, error) {
	var lastStep string
	terminal, sErr := stream(func(e agent.DeployEvent) {
		if e.Terminal {
			return
		}
		lastStep = e.Step
		f.Logf("→ %s", e.Step)
		f.Step(deployStateLabel(e))
	})
	if sErr != nil {
		return agent.DeployEvent{}, friendlyDeployErr(dev, sErr)
	}
	// The terminal event's Step carries the resolution text for the in-flight
	// step (mirroring DeployModel.resolveLast).
	resolved := firstNonEmpty(terminal.Step, lastStep)
	version := firstNonEmpty(terminal.Version, localVersion)
	terminal.Version = version
	switch terminal.State {
	case agent.StateFailed:
		if resolved != "" {
			f.Logf("✗ %s", resolved)
		}
		return terminal, deployFailErr(terminal)
	case agent.StateConfirmedWithErrors:
		if resolved != "" {
			f.Logf("✓ %s", resolved)
		}
		f.Warnf("%s", firstNonEmpty(terminal.Error, "the driver's init handler reported an error"))
		if terminal.ReportURL != "" {
			f.Logf("→ %s", terminal.ReportURL)
		}
		f.Row("version", version)
		f.Step(deployedLabel(version))
		return terminal, nil
	case agent.StateUnconfirmed:
		if resolved != "" {
			f.Logf("⚠ %s", resolved)
		}
		f.Warnf("%s", firstNonEmpty(terminal.Hint, "couldn't confirm the restart — check the controller"))
		f.Step("Deployed (unconfirmed)")
		return terminal, nil
	default: // confirmed (and any unexpected terminal) → success
		if resolved != "" {
			f.Logf("✓ %s", resolved)
		}
		f.Row("version", version)
		f.Step(deployedLabel(version))
		return terminal, nil
	}
}

// deployStateLabel maps a non-terminal deploy state to the present-tense
// in-progress label the frame's spinner line shows while that state is
// current. Branching is on State (the contract), never on Step (a display
// string); an unrecognised state falls back to the agent's wording.
func deployStateLabel(e agent.DeployEvent) string {
	switch e.State {
	case agent.StateStaged:
		// The driver's bytes are on the controller; Director's reinstall is next.
		return "Waiting for Director…"
	case agent.StateReinstalling:
		return "Reinstalling the driver…"
	case agent.StateRestarting:
		return "Restarting the driver…"
	default:
		return e.Step
	}
}

// runDeployPlain streams the deploy as plain lines for non-interactive output.
// It returns the terminal deploy state (for baseline decisions) alongside any
// error.
func runDeployPlain(ctx context.Context, out io.Writer, cl *agent.Client, dev orgctx.Device, filename, hash string, body io.Reader, optIn bool, oldAgentVersion, localVersion string) (agent.DeployState, error) {
	fmt.Fprintf(out, "\nDeploying %s to %s…\n", filename, dev.Name)
	terminal, sErr := streamDeploy(ctx, cl, dev, filename, hash, "", body, optIn, oldAgentVersion, ui.DeployPlain(out))
	if sErr != nil {
		return "", friendlyDeployErr(dev, sErr)
	}
	return reportPlainTerminal(out, terminal, localVersion)
}

// reportPlainTerminal prints a deploy-shaped stream's outcome as plain text.
func reportPlainTerminal(out io.Writer, terminal agent.DeployEvent, localVersion string) (agent.DeployState, error) {
	version := firstNonEmpty(terminal.Version, localVersion)
	switch terminal.State {
	case agent.StateFailed:
		return terminal.State, deployFailErr(terminal)
	case agent.StateConfirmedWithErrors:
		fmt.Fprintf(out, "  ⚠ %s\n", firstNonEmpty(terminal.Error, "the driver's init handler reported an error"))
		if terminal.ReportURL != "" {
			fmt.Fprintln(out, "    Deployment report:")
			fmt.Fprintf(out, "    %s\n", terminal.ReportURL)
		}
		ui.PrintDeploySummaryPlain(out, version)
	case agent.StateUnconfirmed:
		fmt.Fprintf(out, "  ⚠ %s\n", firstNonEmpty(terminal.Hint, "couldn't confirm the restart — check the controller"))
	default:
		ui.PrintDeploySummaryPlain(out, version)
	}
	return terminal.State, nil
}

// streamDeploy runs the streamed deploy and, for a self-deploy (the agent
// reinstalls itself and can't observe its own restart), resolves the terminal by
// polling GET /healthz until the agent's reported version changes.
func streamDeploy(ctx context.Context, cl *agent.Client, dev orgctx.Device, filename, hash, sha string, body io.Reader, optIn bool, oldAgentVersion string, onEvent func(agent.DeployEvent)) (agent.DeployEvent, error) {
	_, terminal, err := cl.DeployStream(ctx, filename, hash, sha, body, optIn, onEvent)
	if err != nil {
		return agent.DeployEvent{}, err
	}
	if terminal.Reason == agent.ReasonSelfDeploy {
		if onEvent != nil { // DeployStream documents onEvent may be nil
			onEvent(agent.DeployEvent{State: agent.StateRestarting, Step: "agent restarting (self-deploy)"})
		}
		terminal = resolveSelfDeploy(ctx, cl, dev, oldAgentVersion)
	}
	return terminal, nil
}

// resolveSelfDeploy polls /healthz until the agent's version flips (the deployed
// build came up) or the poll window elapses.
func resolveSelfDeploy(ctx context.Context, cl *agent.Client, dev orgctx.Device, oldAgentVersion string) agent.DeployEvent {
	ctx, cancel := context.WithTimeout(ctx, selfDeployPollTimeout)
	defer cancel()
	certificateMismatch := false
	for {
		var h agent.Health
		var err error
		cl, h, err = healthWithPinRecovery(ctx, cl, dev)
		if err == nil {
			certificateMismatch = false
		} else if errors.Is(err, agent.ErrKeyMismatch) {
			certificateMismatch = true
		}
		if err == nil && h.AgentVersion != "" && h.AgentVersion != oldAgentVersion {
			return agent.DeployEvent{State: agent.StateConfirmed, Step: "agent restarted", Version: h.AgentVersion, Terminal: true}
		}
		if ctx.Err() != nil {
			if certificateMismatch {
				return agent.DeployEvent{State: agent.StateUnconfirmed, Step: "agent certificate could not be verified",
					Hint: "the driver was written, but the agent's TLS certificate does not match its registered fingerprint — restart could not be confirmed", Terminal: true}
			}
			return agent.DeployEvent{State: agent.StateUnconfirmed, Step: "agent didn't report back in time",
				Hint: "the agent is restarting — re-check shortly", Terminal: true}
		}
		select {
		case <-ctx.Done():
		case <-time.After(selfDeployPollInterval):
		}
	}
}
