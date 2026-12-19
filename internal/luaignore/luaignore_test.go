package luaignore

import (
	"fmt"
	"testing"
)

func TestParseAppliesCommentsToTheirLineOrTheNextLineOfCode(t *testing.T) {
	set := Parse([]byte(`print(a) -- driverforge:ignore-names a
-- driverforge:ignore-xml
-- driverforge:ignore-names b, c -- vendored, defined at runtime
print(Properties["X"], b)
local s = "-- driverforge:ignore-os"
print(d) -- driverforge:ignore-names d driverforge:ignore-xml
-- driverforge:ignore-os

C4:Late()
-- driverforge:ignore-glbals e
`))
	cases := []struct {
		line       int
		kind, name string
		want       bool
	}{
		{1, Names, "a", true},
		{1, Names, "z", false},
		{4, XML, "X", true},
		{4, Names, "b", true},
		{4, Names, "vendored", false}, // after "--" is the reason
		{5, OS, "C4:Anything", false}, // inside a string
		{6, Names, "d", true},
		{6, XML, "Y", true},
		{9, OS, "C4:Late", false}, // a blank line ends the comment's reach
	}
	for _, c := range cases {
		if got := set.Use(c.line, c.kind, c.name); got != c.want {
			t.Errorf("Use(%d, %s, %s) = %v, want %v", c.line, c.kind, c.name, got, c.want)
		}
	}
	if got := fmt.Sprint(texts(set.Unused(OS))); got != "[driverforge:ignore-os@7]" {
		t.Errorf("unused os = %s", got)
	}
	if got := fmt.Sprint(texts(set.Unknown())); got != "[driverforge:glbals e@10]" {
		t.Errorf("unknown = %s", got)
	}
}

func TestUseMarksOnlyTheDirectivesThatMatched(t *testing.T) {
	set := Parse([]byte("C4:A() -- driverforge:ignore-os C4:B\nC4:C() -- driverforge:ignore-os\n"))
	set.Use(1, OS, "C4:A")
	set.Use(2, OS, "C4:C")
	if got := fmt.Sprint(texts(set.Unused(OS))); got != "[driverforge:ignore-os C4:B@1]" {
		t.Errorf("unused = %s", got)
	}
}

func texts(ds []*Directive) []string {
	var out []string
	for _, d := range ds {
		out = append(out, fmt.Sprintf("%s@%d", d.Text(), d.Line))
	}
	return out
}

func TestFileDirectivesCoverTheFileFromTheTop(t *testing.T) {
	set := Parse([]byte(`-- Vendored from upstream.
-- driverforge:ignore-file-names hexdump -- defined by the debug build
-- driverforge:ignore-file-xml

print(hexdump, Properties["Debug Mode"], other)
-- driverforge:ignore-file-os
C4:Late()
`))
	if !set.Use(5, Names, "hexdump") || set.Use(5, Names, "other") || !set.Use(5, XML, "Debug Mode") {
		t.Error("file directives don't cover line 5")
	}
	if set.Use(7, OS, "C4:Late") {
		t.Error("a file directive after the first line of code covers it")
	}
	if got := fmt.Sprint(texts(set.Misplaced())); got != "[driverforge:ignore-file-os@6]" {
		t.Errorf("misplaced = %s", got)
	}
	if len(set.Unused(OS)) != 0 {
		t.Error("a misplaced directive is also reported unused")
	}
}
