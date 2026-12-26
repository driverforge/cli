package agent

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

// CapabilityDriverInvocation is advertised in /healthz capabilities by agents
// that can run an invocation (call, set property, set connection) inside an
// installed driver.
const CapabilityDriverInvocation = "driver-invocation"

// CapabilityDriverStateRead is advertised in /healthz capabilities by agents
// that can read an installed driver's properties and connections.
const CapabilityDriverStateRead = "driver-state-read"

// InvocationKind identifies what an invocation does to the driver.
type InvocationKind string

const (
	// InvocationCall runs a driver function by name: a Control4 callback
	// such as ExecuteCommand or ReceivedFromProxy, or any global function
	// the driver defines.
	InvocationCall InvocationKind = "call"
	// InvocationProperty sets a property, then calls OnPropertyChanged:
	// Director doesn't call it when the driver itself updates a property.
	InvocationProperty InvocationKind = "property"
	// InvocationConnection points one of the driver's network connections at
	// a new address and reconnects it, as changing the address in Composer's
	// Connections tab does.
	InvocationConnection InvocationKind = "connection"
)

// functionName is what a call may name: a Lua identifier.
var functionName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// luaBuiltins are the Lua globals the SDK refuses to call. It drops such a
// call without recording anything, so the CLI refuses it before dispatch
// rather than return a trace ID no event will ever carry. Keep in step with
// LUA_BUILTINS in the SDK.
var luaBuiltins = map[string]bool{
	"assert": true, "collectgarbage": true, "dofile": true, "error": true,
	"gcinfo": true, "getfenv": true, "getmetatable": true, "ipairs": true,
	"load": true, "loadfile": true, "loadstring": true, "module": true,
	"newproxy": true, "next": true, "pairs": true, "pcall": true, "print": true,
	"rawequal": true, "rawget": true, "rawlen": true, "rawset": true,
	"require": true, "select": true, "setfenv": true, "setmetatable": true,
	"tonumber": true, "tostring": true, "type": true, "unpack": true,
	"xpcall": true,
}

// IsFunctionName reports whether name is one a call may name: a Lua
// identifier that isn't one of Lua's built-in functions.
func IsFunctionName(name string) bool { return functionName.MatchString(name) && !luaBuiltins[name] }

// DriverInvocation describes one call, property change or connection
// change. Args are a call's arguments, in order; Value is sent for a property
// change, including an empty string. A connection change names its binding,
// the new address and the connection's ports, which driver.xml declares and
// the driver can't read back.
type DriverInvocation struct {
	Kind    InvocationKind   `json:"kind"`
	Name    string           `json:"name,omitempty"`
	Args    []any            `json:"args,omitempty"`
	Value   string           `json:"-"`
	Binding int              `json:"binding,omitempty"`
	Address string           `json:"address,omitempty"`
	Ports   []ConnectionPort `json:"ports,omitempty"`
}

// ConnectionPort is a port of a network connection. The SDK disconnects every
// port and reconnects those Director opens by itself (Connect); the driver
// reopens the rest as it normally would.
type ConnectionPort struct {
	Number  int    `json:"number"`
	Type    string `json:"type,omitempty"`
	Connect bool   `json:"connect"`
}

// ConnectionChange is the invocation that points conn at address.
func ConnectionChange(conn driverxml.NetworkConnection, address string) DriverInvocation {
	call := DriverInvocation{Kind: InvocationConnection, Name: conn.Name, Binding: conn.Binding, Address: address}
	for _, p := range conn.Ports {
		call.Ports = append(call.Ports, ConnectionPort{Number: p.Number, Type: p.Type, Connect: p.AutoConnect})
	}
	return call
}

// Invoke submits a call, property change or connection change to one
// installed driver on the controller. A nil error means the agent accepted it for delivery. The
// returned trace ID is the ID the SDK will use when it observes the call.
func (c *Client) Invoke(ctx context.Context, filename, deviceID string, call DriverInvocation) (string, error) {
	if call.Kind != InvocationConnection && strings.TrimSpace(call.Name) == "" {
		return "", &Error{Code: "bad_request", Message: "A function or property name is required."}
	}

	body := struct {
		DriverInvocation
		Value *string `json:"value,omitempty"`
	}{DriverInvocation: call}
	switch call.Kind {
	case InvocationCall:
		if !IsFunctionName(call.Name) {
			return "", &Error{Code: "bad_request", Message: "A function name is a Lua identifier, such as ExecuteCommand."}
		}
		if slices.Contains(call.Args, nil) {
			return "", &Error{Code: "bad_request", Message: "A call can't pass null as an argument."}
		}
	case InvocationProperty:
		body.Value = &call.Value
	case InvocationConnection:
		if call.Binding < 1 || strings.TrimSpace(call.Address) == "" {
			return "", &Error{Code: "bad_request", Message: "A connection change needs a binding and an address."}
		}
	default:
		return "", &Error{Code: "bad_request", Message: "Unknown invocation type."}
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := c.invocationRequest(ctx, filename, deviceID, encoded)
	if err != nil {
		return "", err
	}

	var result struct {
		OK      bool   `json:"ok"`
		TraceID string `json:"traceId"`
	}
	if err := c.do(req, &result); err != nil {
		return "", err
	}
	if _, err := hex.DecodeString(result.TraceID); !result.OK || len(result.TraceID) != 32 || err != nil {
		return "", &Error{Code: "invalid_response", Message: "The agent did not acknowledge the callback request."}
	}
	return result.TraceID, nil
}

// DriverSnapshot is a redacted snapshot of a running driver's properties
// and variables. Variable metadata comes from the controller.
type DriverSnapshot struct {
	Properties json.RawMessage `json:"properties"`
	Variables  json.RawMessage `json:"variables"`
}

func (c *Client) ReadDriverSnapshot(ctx context.Context, filename, deviceID string) (DriverSnapshot, error) {
	req, err := c.invocationRequest(ctx, filename, deviceID, []byte(`{"kind":"state"}`))
	if err != nil {
		return DriverSnapshot{}, err
	}

	var result struct {
		OK    bool           `json:"ok"`
		State DriverSnapshot `json:"state"`
	}
	if err := c.do(req, &result); err != nil {
		return DriverSnapshot{}, err
	}
	if !result.OK || result.State.Properties == nil || result.State.Variables == nil {
		return DriverSnapshot{}, &Error{Code: "invalid_response", Message: "The agent did not return the driver state."}
	}
	result.State.Properties = emptyObject(result.State.Properties)
	result.State.Variables = emptyObject(result.State.Variables)
	return result.State, nil
}

// emptyObject returns {} for an empty JSON array. Lua has one table type, so
// a driver with no variables encodes them as [], where one with variables
// encodes an object keyed by ID; the snapshot is always an object.
func emptyObject(raw json.RawMessage) json.RawMessage {
	if string(bytes.Join(bytes.Fields(raw), nil)) == "[]" {
		return json.RawMessage(`{}`)
	}
	return raw
}

func (c *Client) invocationRequest(ctx context.Context, filename, deviceID string, body []byte) (*http.Request, error) {
	id, err := strconv.ParseUint(deviceID, 10, 32)
	if strings.TrimSpace(filename) == "" || err != nil || id == 0 {
		return nil, &Error{Code: "bad_request", Message: "A driver filename and a single device ID are required."}
	}
	req, err := c.authed(ctx, http.MethodPost, c.baseURL+"/invoke", filename, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Driver-Device", strconv.FormatUint(id, 10))

	return req, nil
}
