package driverforgeapi

import (
	"context"
	"encoding/json"
)

type ReplayPreview struct {
	Controller string          `json:"controller"`
	DeviceID   int             `json:"deviceId"`
	Defaults   json.RawMessage `json:"defaults"`
}

type ReplayResult struct {
	TraceID    string `json:"traceId"`
	Controller string `json:"controller"`
	DeviceID   int    `json:"deviceId"`
}

// ReplayTarget is a controller a replay can be sent to: one active in the
// project's organization.
type ReplayTarget struct {
	Controller string `json:"controller"`
	Name       string `json:"name"`
	Hostname   string `json:"hostname"`
}

// ReplayTargets lists the controllers a replay in the project can be sent to.
func (c *Client) ReplayTargets(ctx context.Context, projectID string) ([]ReplayTarget, error) {
	var result struct {
		Targets []ReplayTarget `json:"eventReplayTargets"`
	}
	const query = `query ($projectId: String!) {
		eventReplayTargets(projectId: $projectId)
	}`
	err := c.do(ctx, query, map[string]any{"projectId": projectID}, &result)
	return result.Targets, err
}

// ReplayPreview resolves the replay of an event on its own controller.
func (c *Client) ReplayPreview(ctx context.Context, projectID, traceID string) (ReplayPreview, error) {
	return c.ReplayPreviewOn(ctx, projectID, traceID, "")
}

// ReplayPreviewOn resolves where a replay would run and with what arguments.
// An empty controller means the event's own.
func (c *Client) ReplayPreviewOn(ctx context.Context, projectID, traceID, controller string) (ReplayPreview, error) {
	var result struct {
		Preview ReplayPreview `json:"eventReplayPreview"`
	}
	const query = `query ($projectId: String!, $traceId: String!, $controller: String) {
		eventReplayPreview(projectId: $projectId, traceId: $traceId, controller: $controller)
	}`
	err := c.do(ctx, query, map[string]any{
		"projectId": projectID, "traceId": traceID, "controller": optional(controller),
	}, &result)
	return result.Preview, err
}

// ReplayEvent queues a replay. An empty controller means the event's own.
func (c *Client) ReplayEvent(ctx context.Context, projectID, traceID, controller string, invocation json.RawMessage) (ReplayResult, error) {
	var result struct {
		Replay ReplayResult `json:"replayEvent"`
	}
	const query = `mutation ($projectId: String!, $traceId: String!, $invocation: JSON, $controller: String) {
		replayEvent(projectId: $projectId, traceId: $traceId, invocation: $invocation, controller: $controller)
	}`
	err := c.do(ctx, query, map[string]any{
		"projectId": projectID, "traceId": traceID, "invocation": invocation,
		"controller": optional(controller),
	}, &result)
	return result.Replay, err
}

func optional(value string) any {
	if value == "" {
		return nil
	}
	return value
}
