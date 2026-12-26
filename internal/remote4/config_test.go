package remote4

import "testing"

func TestRuntimeFillsConfigPlaceholders(t *testing.T) {
	rt := startDriverWith(t, RuntimeOptions{
		Configuration: "mock",
		ConfigValues:  map[string]string{"mock.tv.host": "192.168.1.50"},
	}, map[string]string{
		"config.lua":      "return { api = 'https://api.example.com' }\n",
		"config.mock.lua": "return { api = 'http://${mock.tv.host}:8080', raw = '${other}' }\n",
		"driver.lua":      "local c = require('config')\nprint(c.api .. ' ' .. c.raw)\n",
	}, nil)
	if m := awaitMessage(t, rt, "print"); m.Text != "http://192.168.1.50:8080 ${other}" {
		t.Errorf("driver printed %q", m.Text)
	}
}
