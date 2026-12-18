// Package tree gives XML and JSON answers one generic form, so that checks
// and comparisons are written once. An XML element becomes a Node with its
// attributes as strings; a JSON object becomes one with typed values.
package tree

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// Node is one element.
type Node struct {
	Name     string
	Attrs    map[string]any     // string, json.Number, bool or nil
	Children map[string][]*Node // by element name
	// Single marks children that were a plain object in JSON, not an array.
	Single map[string]bool
	// Scalars are arrays of plain values.
	Scalars map[string][]any
}

func newNode(name string) *Node {
	return &Node{Name: name, Attrs: map[string]any{}, Children: map[string][]*Node{}, Single: map[string]bool{}, Scalars: map[string][]any{}}
}

// Parse reads an XML or JSON body. The root of a JSON answer is the value of
// its only key ("MediaContainer"), as in XML.
func Parse(body []byte) (*Node, error) {
	b := bytes.TrimSpace(body)
	if len(b) == 0 {
		return nil, fmt.Errorf("empty body")
	}
	if b[0] == '{' {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			return nil, err
		}
		if len(m) == 1 {
			for k, v := range m {
				if o, ok := v.(map[string]any); ok {
					return fromJSON(k, o), nil
				}
			}
		}
		return fromJSON("", m), nil
	}
	return parseXML(b)
}

func fromJSON(name string, m map[string]any) *Node {
	n := newNode(name)
	for k, v := range m {
		switch v := v.(type) {
		case map[string]any:
			n.Children[k] = []*Node{fromJSON(k, v)}
			n.Single[k] = true
		case []any:
			for _, e := range v {
				if o, ok := e.(map[string]any); ok {
					n.Children[k] = append(n.Children[k], fromJSON(k, o))
				} else {
					n.Scalars[k] = append(n.Scalars[k], e)
				}
			}
			if len(v) == 0 {
				n.Children[k] = []*Node{}
			}
		default:
			n.Attrs[k] = v
		}
	}
	return n
}

func parseXML(b []byte) (*Node, error) {
	dec := xml.NewDecoder(bytes.NewReader(b))
	var stack []*Node
	var root *Node
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := newNode(t.Name.Local)
			for _, a := range t.Attr {
				n.Attrs[a.Name.Local] = a.Value
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.Children[n.Name] = append(p.Children[n.Name], n)
			} else if root == nil {
				root = n
			}
			stack = append(stack, n)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		}
	}
	if root == nil {
		return nil, fmt.Errorf("no XML element")
	}
	return root, nil
}

// Str returns an attribute as a string ("" when absent).
func (n *Node) Str(name string) string {
	if n == nil {
		return ""
	}
	switch v := n.Attrs[name].(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		if v {
			return "1"
		}
		return "0"
	default:
		return fmt.Sprint(v)
	}
}

// Int returns an attribute as an integer, 0 when absent or not a number.
func (n *Node) Int(name string) int {
	i, _ := strconv.Atoi(n.Str(name))
	return i
}

// Has reports whether the attribute is present and not null.
func (n *Node) Has(name string) bool { return n != nil && n.Attrs[name] != nil }

// All returns every child that is an item: XML names items by kind (Video,
// Directory, Track, ...), JSON calls them all Metadata (or Directory, Hub).
func (n *Node) All(names ...string) []*Node {
	var out []*Node
	if n == nil {
		return nil
	}
	for _, name := range names {
		out = append(out, n.Children[name]...)
	}
	return out
}

// Items returns the metadata items of a container in either format.
func (n *Node) Items() []*Node {
	return n.All("Metadata", "Video", "Directory", "Track", "Photo", "Playlist")
}

// First returns the first child with that name, or nil.
func (n *Node) First(name string) *Node {
	if n == nil || len(n.Children[name]) == 0 {
		return nil
	}
	return n.Children[name][0]
}

// Keys returns the names of everything in the node, sorted.
func (n *Node) Keys() []string {
	var out []string
	for k := range n.Attrs {
		out = append(out, k)
	}
	for k := range n.Children {
		out = append(out, k)
	}
	for k := range n.Scalars {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Type names an attribute's JSON type, or for XML the type its text has.
func Type(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case json.Number:
		return "number"
	case string:
		_ = strings.TrimSpace(v)
		return "string"
	default:
		return fmt.Sprintf("%T", v)
	}
}
