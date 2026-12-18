// Package shape compares an answer of the server under test with the real
// server's answer to the same request. Values differ between two servers;
// what must match is the form: which fields exist on which kind of item,
// their types, and the few values apps branch on.
package shape

import (
	"fmt"
	"sort"

	"plexlab/internal/tree"
)

// Issue is one difference.
type Issue struct {
	Path string // e.g. MediaContainer.Metadata(movie).Media.Part.key
	Kind string // missing, type, form, value, empty
	Msg  string
}

// ID names the issue in an allowlist.
func (i Issue) ID() string { return i.Kind + " " + i.Path }

// valueKeys are fields whose value apps branch on. If the reference uses the
// same value on every item of a kind, the tested server must send it as well.
var valueKeys = map[string]bool{"type": true, "identifier": true, "viewGroup": true, "protocol": true, "mediaTagPrefix": true, "streamType": true}

type merged struct {
	count    int
	attrs    map[string]map[string]int // name -> type -> count
	values   map[string]map[string]int
	children map[string]*merged
	single   map[string]bool
	many     map[string]bool
	scalars  map[string]bool
}

func merge(m *merged, n *tree.Node) *merged {
	if m == nil {
		m = &merged{attrs: map[string]map[string]int{}, values: map[string]map[string]int{}, children: map[string]*merged{}, single: map[string]bool{}, many: map[string]bool{}, scalars: map[string]bool{}}
	}
	m.count++
	for k, v := range n.Attrs {
		t := tree.Type(v)
		if t == "null" {
			continue
		}
		if m.attrs[k] == nil {
			m.attrs[k] = map[string]int{}
		}
		m.attrs[k][t]++
		if valueKeys[k] {
			if m.values[k] == nil {
				m.values[k] = map[string]int{}
			}
			m.values[k][n.Str(k)]++
		}
	}
	for k, list := range n.Children {
		if n.Single[k] {
			m.single[k] = true
		} else {
			m.many[k] = true
		}
		for _, c := range list {
			m.children[kindKey(k, c)] = merge(m.children[kindKey(k, c)], c)
		}
	}
	for k := range n.Scalars {
		m.scalars[k] = true
	}
	return m
}

// kindKey separates items of different kinds: a movie and an episode, or a
// video and an audio stream, have different fields.
func kindKey(name string, n *tree.Node) string {
	switch name {
	case "Metadata", "Video", "Directory", "Hub":
		if t := n.Str("type"); t != "" {
			return name + "(" + t + ")"
		}
	case "Stream":
		if t := n.Str("streamType"); t != "" {
			return name + "(" + t + ")"
		}
	}
	return name
}

// Compare reports what the reference answer has and the tested one lacks or
// sends in another form. Extra fields are fine.
//
// A field only counts when every item of that kind has it in the reference;
// a field some items lack is optional there.
func Compare(reference, tested *tree.Node) []Issue {
	var out []Issue
	if reference.Name != tested.Name {
		out = append(out, Issue{reference.Name, "form", fmt.Sprintf("root element is %q", tested.Name)})
		return out
	}
	compare(reference.Name, merge(nil, reference), merge(nil, tested), &out)
	sort.Slice(out, func(i, j int) bool { return out[i].ID() < out[j].ID() })
	return out
}

func compare(path string, ref, got *merged, out *[]Issue) {
	add := func(p, kind, f string, a ...any) { *out = append(*out, Issue{p, kind, fmt.Sprintf(f, a...)}) }
	for k, types := range ref.attrs {
		p := path + "." + k
		total := 0
		for _, n := range types {
			total += n
		}
		g := got.attrs[k]
		if len(g) == 0 {
			if total == ref.count {
				add(p, "missing", "the reference sends it on all %d", ref.count)
			}
			continue
		}
		for t := range g {
			if types[t] == 0 {
				add(p, "type", "is %s, the reference sends %s", t, names(types))
			}
		}
		if n := 0; total == ref.count {
			for _, c := range g {
				n += c
			}
			if n < got.count {
				add(p, "missing", "absent on %d of %d, the reference always sends it", got.count-n, got.count)
			}
		}
		if vals := ref.values[k]; len(vals) == 1 {
			for v := range got.values[k] {
				if vals[v] == 0 {
					add(p, "value", "is %q, the reference always sends %s", v, names(vals))
				}
			}
		}
	}
	for k, c := range ref.children {
		p := path + "." + k
		g := got.children[k]
		if g == nil {
			if c.count >= ref.count {
				add(p, "missing", "the reference has %d", c.count)
			}
			continue
		}
		compare(p, c, g, out)
	}
	for k := range ref.single {
		if got.many[k] && !ref.many[k] {
			add(path+"."+k, "form", "is an array, the reference sends a single object")
		}
	}
	for k := range ref.many {
		if got.single[k] && !ref.single[k] {
			add(path+"."+k, "form", "is a single object, the reference sends an array")
		}
	}
	for k := range ref.scalars {
		if !got.scalars[k] {
			add(path+"."+k, "missing", "the reference sends a list of values")
		}
	}
}

func names(m map[string]int) string {
	var l []string
	for k := range m {
		l = append(l, k)
	}
	sort.Strings(l)
	return fmt.Sprintf("%q", l)
}
