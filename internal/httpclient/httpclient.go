// Package httpclient builds the http.Client every outgoing CLI request uses, so
// each one identifies itself the same way.
//
// The User-Agent carries the release and the platform and nothing else: never
// the command, its arguments, a path or any identity. Release-side access logs
// read it to tell which versions are still in use.
package httpclient

import (
	"fmt"
	"net/http"
	"runtime"
	"time"

	"github.com/driverforge/cli/internal/buildinfo"
)

// UserAgent is "driverforge-cli/<version> (<os>/<arch>)".
func UserAgent() string {
	return fmt.Sprintf("driverforge-cli/%s (%s/%s)", buildinfo.Version, runtime.GOOS, runtime.GOARCH)
}

// New returns a client with the given overall timeout whose requests carry
// UserAgent.
func New(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: Transport(nil)}
}

// Transport wraps base (http.DefaultTransport when nil) so requests carry
// UserAgent. A User-Agent a caller set explicitly is left alone.
func Transport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return userAgentTransport{base: base}
}

type userAgentTransport struct{ base http.RoundTripper }

func (t userAgentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("User-Agent") != "" {
		return t.base.RoundTrip(req)
	}
	// RoundTrippers must not mutate the caller's request.
	clone := req.Clone(req.Context())
	clone.Header.Set("User-Agent", UserAgent())
	return t.base.RoundTrip(clone)
}
