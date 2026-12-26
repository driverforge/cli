package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/driverforge/cli/internal/remote4"
)

// --debug alone connects to the default debugger address; --debug=host:port
// picks another; without the flag no debugger is loaded.
func TestRunDebugFlag(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, ""},
		{[]string{"--debug"}, defaultDebugAddr},
		{[]string{"--debug=10.0.0.5:9000"}, "10.0.0.5:9000"},
	} {
		cmd := newRunCmd()
		if err := cmd.ParseFlags(tc.args); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if got, _ := cmd.Flags().GetString("debug"); got != tc.want {
			t.Errorf("%v: --debug = %q, want %q", tc.args, got, tc.want)
		}
	}
}

// An invocation's result carries its trace ID into run's structured output,
// and a missing function is shown without --verbose.
func TestRunShowsInvocationResults(t *testing.T) {
	no := false
	e := remote4.Event{Kind: remote4.EventCallbackResult, Message: remote4.Message{
		Name: "Ping", Handled: &no, OK: new(bool), TraceID: "abc",
	}}
	*e.Message.OK = true
	if got := runEventOf(e); got.TraceID != "abc" || got.Event != "callback_result" {
		t.Errorf("runEventOf = %+v", got)
	}
	var out bytes.Buffer
	renderRunEvent(&out, e)
	if !strings.Contains(out.String(), "Ping isn't defined in the local driver") {
		t.Errorf("render = %q", out.String())
	}
}
