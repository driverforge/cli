package cli

import "testing"

func TestToFunctionName(t *testing.T) {
	for in, want := range map[string]string{
		"GET_AUTH_LINK":         "GetAuthLink",
		"Debug Mode":            "DebugMode",
		"restart-deploy server": "RestartDeployServer",
		"LIGHT_ON2":             "LightOn2",
	} {
		if got := toFunctionName(in); got != want {
			t.Errorf("toFunctionName(%q) = %q, want %q", in, got, want)
		}
	}
}
