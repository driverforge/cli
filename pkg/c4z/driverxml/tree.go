package driverxml

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Node is an element of driver.xml with the line it starts on, for checks
// that report where a declaration is.
type Node struct {
	Name     string
	Attrs    map[string]string
	Text     string // the element's own text, trimmed
	Line     int
	Children []*Node
}

// ParseTree reads driver.xml into its element tree. Like Director, it is
// lenient about entities and unclosed HTML in descriptions.
func ParseTree(src []byte) (*Node, error) {
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	var (
		root  *Node
		stack []*Node
		text  []*strings.Builder
	)
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("driverxml: reading driver.xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			// The line the start tag ends on: its own line, for every
			// element written on one.
			line, _ := dec.InputPos()
			node := &Node{Name: t.Name.Local, Attrs: map[string]string{}, Line: line}
			for _, attr := range t.Attr {
				node.Attrs[attr.Name.Local] = attr.Value
			}
			if len(stack) == 0 {
				if root != nil {
					return nil, errors.New("driverxml: reading driver.xml: more than one root element")
				}
				root = node
			} else {
				parent := stack[len(stack)-1]
				parent.Children = append(parent.Children, node)
			}
			stack = append(stack, node)
			text = append(text, &strings.Builder{})
		case xml.CharData:
			if len(text) > 0 {
				text[len(text)-1].Write(t)
			}
		case xml.EndElement:
			if len(stack) == 0 {
				continue
			}
			stack[len(stack)-1].Text = strings.TrimSpace(text[len(text)-1].String())
			stack, text = stack[:len(stack)-1], text[:len(text)-1]
		}
	}
	if root == nil {
		return nil, errors.New("driverxml: reading driver.xml: no root element")
	}
	return root, nil
}

// Child returns the first child element named name, matched without regard
// to case, or nil.
func (n *Node) Child(name string) *Node {
	if n == nil {
		return nil
	}
	for _, child := range n.Children {
		if strings.EqualFold(child.Name, name) {
			return child
		}
	}
	return nil
}

// All returns every child element named name.
func (n *Node) All(name string) []*Node {
	if n == nil {
		return nil
	}
	var out []*Node
	for _, child := range n.Children {
		if strings.EqualFold(child.Name, name) {
			out = append(out, child)
		}
	}
	return out
}

// Path follows a chain of child names from n, returning the last element, or
// nil when any is missing.
func (n *Node) Path(names ...string) *Node {
	for _, name := range names {
		n = n.Child(name)
	}
	return n
}

// Has reports whether n has a child element named name.
func (n *Node) Has(name string) bool { return n.Child(name) != nil }

// Value returns the text of the first child named name, or "".
func (n *Node) Value(name string) string {
	if child := n.Child(name); child != nil {
		return child.Text
	}
	return ""
}

// Attr returns an attribute matched without regard to case.
func (n *Node) Attr(name string) (string, bool) {
	if n == nil {
		return "", false
	}
	for key, value := range n.Attrs {
		if strings.EqualFold(key, name) {
			return value, true
		}
	}
	return "", false
}

// Capability is an element of driver.xml's <capabilities>: what the driver
// tells its proxy it can do.
type Capability struct {
	Name     string
	Value    string // the element's text, trimmed
	Line     int
	Children int // child elements, for a capability that holds a structure
}

// ReadCapabilities returns the capabilities driver.xml declares, in order.
func ReadCapabilities(src []byte) ([]Capability, error) {
	root, err := ParseTree(src)
	if err != nil {
		return nil, err
	}
	var caps []Capability
	declared := root.Child("capabilities")
	if declared == nil {
		return nil, nil
	}
	for _, node := range declared.Children {
		caps = append(caps, Capability{Name: node.Name, Value: node.Text, Line: node.Line, Children: len(node.Children)})
	}
	return caps, nil
}
