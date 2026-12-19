package cli

import "testing"

func TestTemplateCLIVersionPinsReleases(t *testing.T) {
	for version, want := range map[string]string{
		"1.4.2":       "1.4.2",
		"v1.4.2":      "1.4.2",
		"dev":         "latest",
		"1.4.2-rc.1":  "latest",
		"1.4.2-dirty": "latest",
		"":            "latest",
	} {
		if got := templateCLIVersion(version); got != want {
			t.Errorf("templateCLIVersion(%q) = %q, want %q", version, got, want)
		}
	}
}
