package metrics

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/driverforge/cli/internal/background"
)

// sendTimeout bounds one event's delivery, mirroring updatecheck's deliberately
// short network budget.
const sendTimeout = 3 * time.Second

// Client delivers telemetry to the configured sinks as events happen, in the
// background: Track returns immediately and never waits on the network. The
// process gives in-flight sends a short grace period at exit (see package
// background); one that has not finished by then is dropped. It is safe to use
// as a nil pointer (all methods no-op), so callers never need a nil guard. When
// metrics are disabled (no consent or an opt-out env var), Track is a no-op.
type Client struct {
	enabled bool
	sinks   []Sink

	mu sync.Mutex
	id Identity
}

// New builds a Client from the loaded config. Metrics are enabled only when the
// user has granted consent and no opt-out env var is set.
func New(cfg Config) *Client {
	return &Client{
		enabled: cfg.MetricsConsent == ConsentGranted && !optedOut(),
		id:      Identity{DeviceID: cfg.AnonymousID},
		sinks:   defaultSinks(),
	}
}

// SetUser attaches the signed-in account's subject id, uniting this install's
// events with the user's server-side analytics person. A no-op on a nil/
// disabled client or an empty subject (signed-out runs stay device-only).
func (c *Client) SetUser(sub string) {
	if !c.Enabled() || sub == "" {
		return
	}
	c.mu.Lock()
	c.id.UserID = sub
	c.mu.Unlock()
}

// SetOrg attaches the active organization id, dimensioning this run's events
// for org-level analysis. A no-op on a nil/disabled client or an empty id.
func (c *Client) SetOrg(orgID string) {
	if !c.Enabled() || orgID == "" {
		return
	}
	c.mu.Lock()
	c.id.OrgID = orgID
	c.mu.Unlock()
}

// Enabled reports whether telemetry will actually be collected/sent.
func (c *Client) Enabled() bool { return c != nil && c.enabled }

// Track sends a business event to every sink in the background (no-op when
// disabled). Errors are swallowed; Track never affects the caller.
func (c *Client) Track(e BusinessEvent) {
	if !c.Enabled() {
		return
	}
	c.mu.Lock()
	id := c.id
	c.mu.Unlock()

	events := []BusinessEvent{e}
	for _, s := range c.sinks {
		background.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
			defer cancel()
			_ = s.Send(ctx, id, events) // best-effort
		})
	}
}

// optedOut reports whether telemetry is disabled by environment. CI is treated
// as opted-out so automated runs never emit (and are never prompted).
func optedOut() bool {
	return os.Getenv("DO_NOT_TRACK") != "" || os.Getenv("CI") != ""
}
