package c4api

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestVersionTableAndExportAgree(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteVersions(&buf); err != nil {
		t.Fatal(err)
	}
	var data VersionTable
	if err := json.Unmarshal(buf.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Versions) < 200 || len(data.NoStatedVersion) == 0 || len(data.Revision) != 40 {
		t.Fatalf("incomplete source metadata or call table")
	}
	for method, expected := range map[string]string{
		"C4:GetDriverConfigInfo": "2.8.0", "C4:GetTime": "3.2.3", "C4:FileOpen": "1.6.0",
		"C4:SendToProxy": "1.6.0", "C4:GetDriverConfigInfoById": "4.2.0", "C4:MQTT": "",
		// The URL interface is 2.10.5; the urlGet family it replaces is older.
		"C4:url": "2.10.5", "C4:urlGet": "",
	} {
		got, err := Since(method)
		if err != nil || got != expected || got != data.Versions[method] {
			t.Errorf("%s since %q, expected %q, err = %v", method, got, expected, err)
		}
	}
}
