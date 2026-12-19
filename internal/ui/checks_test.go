package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestChecksBlock(t *testing.T) {
	flat := func(s string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(s), "┃", " ")), " ")
	}
	cases := []struct {
		name  string
		in    Checks
		wants []string
	}{
		{"all passed", Checks{Subject: "Driver checks", Rows: []CheckRow{{Name: "proxies"}, {Name: "names"}}, Notes: []string{"an advisory"}},
			[]string{"✓ Driver checks passed proxies passed names passed ⚠ an advisory"}},
		{"skipped", Checks{Subject: "Driver checks", Rows: []CheckRow{{Name: "proxies", Status: CheckSkipped, Detail: "none declared"}, {Name: "names"}}, Tips: []string{"declare them"}},
			[]string{"⚠ Driver checks passed 1 skipped", "proxies skipped none declared", "💡 declare them"}},
		{"failed", Checks{Subject: "Driver checks", Rows: []CheckRow{{Name: "names", Status: CheckFailed, Detail: "1 problem"}}, Problems: []string{"a.lua(2): error x: y"}},
			[]string{"✗ Driver checks failed", "names failed 1 problem", "✗ a.lua(2): error x: y"}},
		{"nothing ran", Checks{Subject: "Driver checks", Rows: []CheckRow{{Name: "OS", Status: CheckSkipped}}},
			[]string{"⚠ Nothing was checked 1 skipped"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := flat(ChecksBlock(tc.in))
			for _, want := range tc.wants {
				if !strings.Contains(got, want) {
					t.Errorf("got %q, want it to contain %q", got, want)
				}
			}
		})
	}
}
