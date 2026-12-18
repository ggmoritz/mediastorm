// Package schema checks JSON answers against Plex's published OpenAPI
// document (spec/openapi.json, Apache 2.0). The document rarely marks fields
// as required, so it mostly proves types and enum values; which fields must be
// there is what the recordings of the real server are for (package shape).
package schema

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strings"
)

type object = map[string]any

// Spec is a loaded document.
type Spec struct {
	root  object
	paths []pathRule
}

type pathRule struct {
	template string
	re       *regexp.Regexp
	literal  int // number of literal segments: the most specific rule wins
	ops      object
}

// Issue is one violation.
type Issue struct {
	Path string // below the root, array indexes as []
	Msg  string
}

// Load reads the document.
func Load(file string) (*Spec, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	s := &Spec{}
	if err := json.Unmarshal(b, &s.root); err != nil {
		return nil, err
	}
	paths, _ := s.root["paths"].(object)
	for tpl, ops := range paths {
		rule := pathRule{template: tpl, ops: ops.(object)}
		var re strings.Builder
		re.WriteString("^")
		for _, seg := range strings.Split(strings.TrimPrefix(tpl, "/"), "/") {
			re.WriteString("/")
			if strings.Contains(seg, "{") {
				re.WriteString(`[^/]+`)
			} else {
				re.WriteString(regexp.QuoteMeta(seg))
				rule.literal++
			}
		}
		re.WriteString("/?$")
		rule.re = regexp.MustCompile(re.String())
		s.paths = append(s.paths, rule)
	}
	sort.Slice(s.paths, func(i, j int) bool {
		if s.paths[i].literal != s.paths[j].literal {
			return s.paths[i].literal > s.paths[j].literal
		}
		return s.paths[i].template < s.paths[j].template
	})
	return s, nil
}

// Operation returns the path template a request falls under ("" = unknown).
func (s *Spec) Operation(method, path string) string {
	for _, p := range s.paths {
		if p.re.MatchString(path) && p.ops[strings.ToLower(method)] != nil {
			return p.template
		}
	}
	return ""
}

// Check validates a JSON body. known is false when the document has no JSON
// schema for that answer.
func (s *Spec) Check(method, path string, status int, body []byte) (issues []Issue, known bool) {
	sch := s.responseSchema(method, path, status)
	if sch == nil {
		return nil, false
	}
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return []Issue{{"", "not JSON: " + err.Error()}}, true
	}
	seen := map[Issue]bool{}
	s.validate(sch, v, "", 0, func(i Issue) {
		if !seen[i] {
			seen[i] = true
			issues = append(issues, i)
		}
	})
	return issues, true
}

func (s *Spec) responseSchema(method, path string, status int) object {
	for _, p := range s.paths {
		op, _ := p.ops[strings.ToLower(method)].(object)
		if op == nil || !p.re.MatchString(path) {
			continue
		}
		res, _ := op["responses"].(object)
		r := s.deref(res[fmt.Sprint(status)])
		content, _ := r["content"].(object)
		js, _ := content["application/json"].(object)
		return s.deref(js["schema"])
	}
	return nil
}

func (s *Spec) deref(v any) object {
	o, _ := v.(object)
	for range 20 {
		ref, ok := o["$ref"].(string)
		if !ok {
			return o
		}
		var cur any = s.root
		for _, k := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			m, _ := cur.(object)
			cur = m[strings.NewReplacer("~1", "/", "~0", "~").Replace(k)]
		}
		o, _ = cur.(object)
	}
	return nil
}

func (s *Spec) validate(sch object, v any, path string, depth int, report func(Issue)) {
	sch = s.deref(sch)
	if sch == nil || depth > 60 {
		return
	}
	for _, sub := range list(sch["allOf"]) {
		s.validate(sub, v, path, depth+1, report)
	}
	for _, kw := range []string{"oneOf", "anyOf"} {
		alts := list(sch[kw])
		if len(alts) == 0 {
			continue
		}
		ok := false
		for _, sub := range alts {
			bad := false
			s.validate(sub, v, path, depth+1, func(Issue) { bad = true })
			ok = ok || !bad
		}
		if !ok {
			report(Issue{path, "matches none of the documented forms"})
		}
	}
	if want := types(sch["type"]); len(want) > 0 {
		got := typeOf(v)
		ok := false
		for _, w := range want {
			ok = ok || w == got || w == "number" && got == "integer"
		}
		if !ok {
			report(Issue{path, fmt.Sprintf("is %s, documented as %s", got, strings.Join(want, " or "))})
			return
		}
	}
	if enum, ok := sch["enum"].([]any); ok {
		found := false
		for _, e := range enum {
			found = found || fmt.Sprint(e) == fmt.Sprint(v)
		}
		if !found {
			report(Issue{path, fmt.Sprintf("value %q is not one of the documented %v", fmt.Sprint(v), enum)})
		}
	}
	switch v := v.(type) {
	case object:
		props, _ := sch["properties"].(object)
		for _, r := range asList(sch["required"]) {
			if _, ok := v[fmt.Sprint(r)]; !ok {
				report(Issue{join(path, fmt.Sprint(r)), "is missing, documented as required"})
			}
		}
		for k, e := range v {
			if p, ok := props[k]; ok {
				s.validate(s.deref(p), e, join(path, k), depth+1, report)
			} else if ap, ok := sch["additionalProperties"].(object); ok {
				s.validate(ap, e, join(path, k), depth+1, report)
			}
		}
	case []any:
		items := s.deref(sch["items"])
		for _, e := range v {
			s.validate(items, e, path+"[]", depth+1, report)
		}
	}
}

func join(p, k string) string {
	if p == "" {
		return k
	}
	return p + "." + k
}

func asList(v any) []any { l, _ := v.([]any); return l }

func list(v any) []object {
	var out []object
	for _, e := range asList(v) {
		if o, ok := e.(object); ok {
			out = append(out, o)
		}
	}
	return out
}

func types(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, e := range v {
			out = append(out, fmt.Sprint(e))
		}
		return out
	}
	return nil
}

func typeOf(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case float64:
		if v == math.Trunc(v) {
			return "integer"
		}
		return "number"
	case []any:
		return "array"
	}
	return "object"
}
