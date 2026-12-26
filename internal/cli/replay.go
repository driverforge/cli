package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/driverforgeapi"
	"github.com/spf13/cobra"
)

func newReplayCmd() *cobra.Command {
	var scope scopeFlags
	var override, device string
	var preview, confirm bool
	cmd := &cobra.Command{
		Use:   "replay <traceId>",
		Short: "Replay a captured callback on a development controller",
		Long: `Replay a captured callback on a development controller.

By default the callback runs on the controller it was captured on. Pass
--device to run it on another controller in the organization instead; the
driver must have reported from that controller, so its instance there is known.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			traceID := strings.ToLower(args[0])
			if !traceIDRE.MatchString(traceID) || traceID == strings.Repeat("0", 32) {
				return clierr.WithCode(clierr.User("Invalid event trace ID.", "Pass the 32-character trace ID of a captured event."), "bad_request")
			}
			if preview == confirm {
				return clierr.WithCode(clierr.User("Choose whether to preview or run the replay.",
					"Use --preview to see the captured inputs. Use --confirm only when ready to run the callback."), "input_required")
			}
			var invocation json.RawMessage
			if cmd.Flags().Changed("invocation") {
				var object map[string]json.RawMessage
				if preview || json.Unmarshal([]byte(override), &object) != nil || object == nil {
					return clierr.WithCode(clierr.User("Invalid replay arguments.",
						"Pass an edited JSON object with --invocation when running with --confirm."), "bad_request")
				}
				invocation = json.RawMessage(override)
			}
			ctx := cmd.Context()
			api := driverforgeapi.New()
			resolved, err := resolveProjectScope(ctx, api, scopeInputs(scope))
			if err != nil {
				return err
			}
			projectID := resolved.project.ID
			controller := ""
			if device != "" {
				targets, err := api.ReplayTargets(ctx, projectID)
				if err != nil {
					return err
				}
				if controller, err = matchReplayTarget(targets, device); err != nil {
					return err
				}
			}
			if preview {
				data, err := api.ReplayPreviewOn(ctx, projectID, traceID, controller)
				if err != nil {
					return replayErr(err)
				}
				format := json.NewEncoder(cmd.OutOrStdout())
				format.SetIndent("", "  ")
				return format.Encode(data)
			}
			result, err := api.ReplayEvent(ctx, projectID, traceID, controller, invocation)
			if err != nil {
				return replayErr(err)
			}
			if !traceIDRE.MatchString(result.TraceID) {
				return clierr.WithCode(clierr.User("The replay outcome is unknown.", "Check Anvil before attempting the callback again."), "invalid_response")
			}
			doc := map[string]string{"status": "queued", "traceId": result.TraceID, "replayOf": traceID}
			if result.Controller != "" {
				doc["controller"] = result.Controller
			}
			return emit(cmd, doc, func(w io.Writer) error {
				if result.Controller == "" {
					_, err := fmt.Fprintf(w, "Replay queued. Trace ID: %s\n", result.TraceID)
					return err
				}
				_, err := fmt.Fprintf(w, "Replay queued on %s, driver instance %d. Trace ID: %s\n",
					result.Controller, result.DeviceID, result.TraceID)
				return err
			})
		},
	}
	cmd.Flags().StringVar(&scope.org, "org", "", "organization name, slug, or ID")
	cmd.Flags().StringVar(&scope.project, "project", "", "project name, slug, or ID")
	cmd.Flags().BoolVar(&preview, "preview", false, "show the target and captured arguments without replaying")
	cmd.Flags().BoolVar(&confirm, "confirm", false, "confirm the callback may have real effects on the development controller")
	cmd.Flags().StringVar(&override, "invocation", "", "edited invocation JSON from --preview")
	cmd.Flags().StringVar(&device, "device", "", "controller to replay on (name, hostname, or id; default: the one the event came from)")
	return cmd
}

// replayErr passes on graph's refusals, which are written for the user: an
// event or controller replay cannot use, missing access, or a replay already
// waiting for the controller. Graph reports every refusal with the same
// error code, so they are told apart by message.
func replayErr(err error) error {
	var ge *driverforgeapi.GraphError
	if !errors.As(err, &ge) {
		return err
	}
	msg := strings.ToLower(ge.Message)
	switch {
	case strings.Contains(msg, "not reported from that controller") || strings.Contains(msg, "not an active device"):
		return clierr.WithCode(clierr.Wrap(err, ge.Message,
			"Pick a controller the driver runs on, or omit --device to use the event's own."), codeDeviceNotFound)
	case strings.Contains(msg, "could not be found") || strings.Contains(msg, "does not identify"):
		return clierr.WithCode(clierr.Wrap(err, ge.Message,
			"Only ExecuteCommand, ReceivedFromProxy and OnPropertyChanged events from a known driver instance can be replayed."), codeEntryNotFound)
	case strings.Contains(msg, "permission"):
		return clierr.WithCode(clierr.Wrap(err, ge.Message, "Ask an organization admin for access to this project."), codeForbidden)
	case strings.Contains(msg, "already has a replay waiting"):
		return clierr.Wrap(err, ge.Message, "Wait for it to run or expire (30 seconds), then try again.")
	}
	return err
}

// replayTargetMatches reports whether query names t: its id with or without
// separators, its name, or its hostname.
func replayTargetMatches(t driverforgeapi.ReplayTarget, query string) bool {
	if id := bareHardwareID(query); id != "" && id == bareHardwareID(t.Controller) {
		return true
	}
	if strings.EqualFold(query, t.Name) {
		return true
	}
	return t.Hostname != "" && strings.EqualFold(query, t.Hostname)
}

// bareHardwareID keeps only an id's hex digits, upper-cased, so
// 00:0F:FF:AA, 000fffaa and 000FFFAA compare equal.
func bareHardwareID(id string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return r
		}
		return -1
	}, id))
}

// matchReplayTarget finds the controller --device names among those active in
// the organization: by id with or without separators, or by name or hostname.
func matchReplayTarget(targets []driverforgeapi.ReplayTarget, query string) (string, error) {
	var matches []driverforgeapi.ReplayTarget
	for _, t := range targets {
		if replayTargetMatches(t, query) {
			matches = append(matches, t)
		}
	}
	if len(matches) == 1 {
		return matches[0].Controller, nil
	}
	names := make([]string, 0, len(targets))
	for _, t := range targets {
		names = append(names, fmt.Sprintf("%s (%s)", t.Name, t.Controller))
	}
	if len(matches) > 1 {
		return "", clierr.WithCode(clierr.User(fmt.Sprintf("More than one controller matches %q.", query),
			"Pass the controller id with --device instead."), codeContextAmbiguous)
	}
	hint := "This organization has no active controllers."
	if len(names) > 0 {
		hint = "Active controllers: " + strings.Join(names, ", ") + "."
	}
	return "", clierr.WithCode(clierr.User(fmt.Sprintf("No active controller in this organization matches %q.", query), hint), codeDeviceNotFound)
}
