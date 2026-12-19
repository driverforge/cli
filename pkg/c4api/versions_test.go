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

// The reference writes object methods, callbacks and a few misnamed pages as
// C4 calls. Only calls a driver makes on C4 belong in the table.
func TestVersionsListOnlyC4Calls(t *testing.T) {
	for _, name := range []string{"C4:ReadUntil", "C4:Close", "C4:TicketId", "C4:Ping", "C4:OnBindingChanged", "C4:GetPrivateKeyPassword", "C4:htoh_1", "C4:ntoh_1", "C4:hton_s", "C4:htonl"} {
		if since, err := Since(name); err != nil || since != "" {
			t.Errorf("Since(%q) = %q, %v; want no entry", name, since, err)
		}
	}
	for name, want := range map[string]string{"C4:CreateTCPClient": "1.6.0", "C4:GetUname": "3.3.1", "C4:url": "2.10.5", "C4:hton_l": "1.6.0", "C4:ntoh_l": "1.6.0"} {
		if since, err := Since(name); err != nil || since != want {
			t.Errorf("Since(%q) = %q, %v; want %q", name, since, err, want)
		}
	}
}
