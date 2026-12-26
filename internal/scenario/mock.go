package scenario

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/driverforge/cli/internal/httpclient"
)

// Mock is a device mock's control endpoints (docs/device-mocks.md).
type Mock interface {
	Reset(ctx context.Context) error
	State(ctx context.Context) (MockState, error)
	SetState(ctx context.Context, state map[string]any) error
	Advance(ctx context.Context, d time.Duration) error
	Fault(ctx context.Context, name string, enabled bool) error
}

// MockState is GET /_mock/state.
type MockState struct {
	State    any              `json:"state"`
	Requests []map[string]any `json:"requests"`
	Time     string           `json:"time,omitempty"`
	Faults   []string         `json:"faults,omitempty"`
}

// HTTPMock talks to a mock's control endpoints at a base URL.
type HTTPMock struct {
	Base   string
	Client *http.Client
}

// NewHTTPMock checks base is an http(s) URL and returns its client.
func NewHTTPMock(base string) (*HTTPMock, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%q isn't an http:// or https:// URL", base)
	}
	return &HTTPMock{
		Base:   strings.TrimSuffix(u.String(), "/"),
		Client: httpclient.New(15 * time.Second),
	}, nil
}

func (m *HTTPMock) Reset(ctx context.Context) error {
	return m.call(ctx, http.MethodPost, "/_mock/reset", struct{}{}, nil)
}

func (m *HTTPMock) State(ctx context.Context) (MockState, error) {
	var s MockState
	err := m.call(ctx, http.MethodGet, "/_mock/state", nil, &s)
	return s, err
}

func (m *HTTPMock) SetState(ctx context.Context, state map[string]any) error {
	return m.call(ctx, http.MethodPost, "/_mock/state", jsonable(state), nil)
}

func (m *HTTPMock) Advance(ctx context.Context, d time.Duration) error {
	return m.call(ctx, http.MethodPost, "/_mock/advance", map[string]any{"seconds": d.Seconds()}, nil)
}

func (m *HTTPMock) Fault(ctx context.Context, name string, enabled bool) error {
	return m.call(ctx, http.MethodPost, "/_mock/faults", map[string]any{"name": name, "enabled": enabled}, nil)
}

// MockError is a mock that answered a control request with a failure.
type MockError struct {
	Path    string
	Status  int
	Message string
}

func (e *MockError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("the mock answered %s with %d: %s", e.Path, e.Status, e.Message)
	}
	return fmt.Sprintf("the mock answered %s with %d", e.Path, e.Status)
}

func (m *HTTPMock) call(ctx context.Context, method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, m.Base+path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := m.Client.Do(req)
	if err != nil {
		return fmt.Errorf("mock: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("mock: reading %s: %w", path, err)
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		return &MockError{Path: path, Status: resp.StatusCode, Message: e.Error}
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("mock: %s didn't answer with the convention's JSON: %w", path, err)
	}
	return nil
}
