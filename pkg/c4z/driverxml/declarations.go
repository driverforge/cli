package driverxml

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Declared is one named element of driver.xml with the line it starts on.
type Declared struct {
	Name string
	Line int
}

// Action is a <config><actions><action> entry. Command is the value Director
// passes to ExecuteCommand as tParams.ACTION.
type Action struct {
	Declared
	Command string
}

// Conditional is a static <conditional>. ID and SortOrder are kept as written,
// so a missing or malformed value can be reported.
type Conditional struct {
	Declared
	ID        string
	SortOrder string
	HasSort   bool
}

// Declarations are the parts of driver.xml that the driver's Lua must agree with.
type Declarations struct {
	Properties   []Declared
	Actions      []Action
	Conditionals []Conditional
}

// ReadDeclarations reads the properties, actions and static conditionals a
// driver.xml declares, with the line each starts on.
func ReadDeclarations(src []byte) (Declarations, error) {
	var out Declarations
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.Strict = false
	var path []string
	var text strings.Builder
	var item struct {
		kind    string
		line    int
		depth   int
		fields  map[string]string
		present map[string]bool
	}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return out, fmt.Errorf("driverxml: reading declarations: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			path = append(path, t.Name.Local)
			text.Reset()
			if kind := declarationKind(path); kind != "" {
				line, _ := dec.InputPos()
				item.kind, item.line, item.depth = kind, line, len(path)
				item.fields, item.present = map[string]string{}, map[string]bool{}
			}
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			if item.kind != "" && len(path) == item.depth+1 {
				item.fields[t.Name.Local] = strings.TrimSpace(text.String())
				item.present[t.Name.Local] = true
			}
			if item.kind != "" && len(path) == item.depth {
				out.add(item.kind, item.line, item.fields, item.present)
				item.kind = ""
			}
			path = path[:len(path)-1]
			text.Reset()
		}
	}
	return out, nil
}

func (d *Declarations) add(kind string, line int, fields map[string]string, present map[string]bool) {
	declared := Declared{Name: fields["name"], Line: line}
	switch kind {
	case "property":
		d.Properties = append(d.Properties, declared)
	case "action":
		d.Actions = append(d.Actions, Action{Declared: declared, Command: fields["command"]})
	case "conditional":
		d.Conditionals = append(d.Conditionals, Conditional{
			Declared: declared, ID: fields["id"], SortOrder: fields["sort_order"], HasSort: present["sort_order"],
		})
	}
}

var declarationPaths = map[string][][]string{
	"property":    {{"devicedata", "config", "properties", "property"}},
	"action":      {{"devicedata", "config", "actions", "action"}},
	"conditional": {{"devicedata", "config", "conditionals", "conditional"}, {"devicedata", "conditionals", "conditional"}},
}

func declarationKind(path []string) string {
	for kind, candidates := range declarationPaths {
		for _, candidate := range candidates {
			if equalFold(path, candidate) {
				return kind
			}
		}
	}
	return ""
}

func equalFold(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}
